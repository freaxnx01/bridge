package usage

import (
	"path/filepath"
	"strings"
)

// The three populations the weekly report separates. Pipeline runs come from
// bridge's own ledger; the other two are told apart by a session's cwd.
const (
	SourceInteractive = "interactive"
	SourceAutopilot   = "autopilot"
	SourcePipeline    = "pipeline"
)

// worktreeMarkers are the path segments under which a repo's worktrees live.
// Everything below one of them belongs to the repo above it.
var worktreeMarkers = []string{"/.worktrees/", "/.claude/worktrees/"}

// Classifier turns a transcript entry's cwd into the labels the report groups
// by. Home is the operator's home directory; AutopilotRoot is where
// agent-workflow clones repos for its headless enrich sessions.
type Classifier struct {
	Home          string
	AutopilotRoot string
}

// Source says which population an entry belongs to.
//
// Autopilot is a path-prefix match on the cleaned cwd, never a substring: an
// ordinary worktree named "autopilot" is interactive work, and on this host one
// exists.
func (c Classifier) Source(e Entry) string {
	if e.Cwd == "" {
		return c.sourceFromProjectDir(e.ProjectDir)
	}
	if underRoot(e.Cwd, c.AutopilotRoot) {
		return SourceAutopilot
	}
	return SourceInteractive
}

// sourceFromProjectDir is the fallback for a row without a cwd. Claude Code
// names a project directory after the cwd with "/" and "." replaced by "-", so
// the autopilot root has a recognisable mangled form.
func (c Classifier) sourceFromProjectDir(projectDir string) string {
	if c.AutopilotRoot != "" && strings.HasPrefix(projectDir, mangle(c.AutopilotRoot)) {
		return SourceAutopilot
	}
	return SourceInteractive
}

// Project is the repo an entry's cost belongs to: the cwd relative to Home with
// any worktree segment cut off, so one repo's cost does not scatter across its
// short-lived worktree directories.
func (c Classifier) Project(e Entry) string {
	if e.Cwd == "" {
		return e.ProjectDir
	}
	if underRoot(e.Cwd, c.AutopilotRoot) {
		return SourceAutopilot + "/" + firstSegmentBelow(e.Cwd, c.AutopilotRoot)
	}
	return c.relativeToHome(cutAtWorktree(e.Cwd))
}

// Worktree is the worktree directory a cwd sits in, or empty for a checkout
// worked on directly.
func Worktree(cwd string) string {
	path := filepath.ToSlash(filepath.Clean(cwd))
	for _, marker := range worktreeMarkers {
		if _, rest, ok := strings.Cut(path, marker); ok {
			name, _, _ := strings.Cut(rest, "/")
			return name
		}
	}
	return ""
}

// relativeToHome shortens a path below Home, and leaves anything else absolute
// rather than inventing a relation that does not hold.
func (c Classifier) relativeToHome(path string) string {
	if c.Home == "" || !underRoot(path, c.Home) {
		return path
	}
	rel, err := filepath.Rel(filepath.Clean(c.Home), filepath.Clean(path))
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

// cutAtWorktree drops the worktree marker and everything after it.
func cutAtWorktree(cwd string) string {
	path := filepath.ToSlash(filepath.Clean(cwd))
	for _, marker := range worktreeMarkers {
		if base, _, ok := strings.Cut(path, marker); ok {
			return base
		}
	}
	return path
}

// firstSegmentBelow is the directory directly below root that path sits in.
func firstSegmentBelow(path, root string) string {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	return first
}

// underRoot reports whether path is root or below it. Comparing cleaned paths
// with a trailing separator is what keeps a sibling directory whose name merely
// starts with root's (".../autopilot-old") out.
func underRoot(path, root string) bool {
	if root == "" {
		return false
	}
	p, r := filepath.Clean(path), filepath.Clean(root)
	return p == r || strings.HasPrefix(p, r+string(filepath.Separator))
}

// mangle is how Claude Code names a project directory after a cwd: every "/"
// and "." becomes a "-".
func mangle(path string) string {
	return strings.NewReplacer("/", "-", ".", "-").Replace(filepath.ToSlash(filepath.Clean(path)))
}
