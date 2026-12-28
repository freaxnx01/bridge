package nav

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/gitauth"
	"github.com/freaxnx01/bridge/internal/launcher"
	"github.com/freaxnx01/bridge/internal/worktree"
)

func loadLocalReposCmd(roots []string) tea.Cmd {
	return func() tea.Msg {
		var rows []repoRow
		seen := map[string]bool{}
		for _, root := range roots {
			repos, err := core.DiscoverRepos(root)
			if err != nil {
				continue
			}
			for _, r := range repos {
				if seen[r.Path] {
					continue
				}
				seen[r.Path] = true
				rows = append(rows, repoRow{label: repoLabel(r), repo: r})
			}
		}
		sortRepoRows(rows)
		return reposMsg{rows: rows}
	}
}

// loadRecentCmd reads the MRU file (read-only) and returns its paths, most-
// recent-first. A read error is swallowed to an empty list, matching nav's
// best-effort loaders.
func loadRecentCmd(path string) tea.Cmd {
	return func() tea.Msg {
		paths, _ := core.LoadMRU(path)
		return recentMsg{paths: paths}
	}
}

// forgetRecentCmd removes path from the MRU file off the Update loop, since
// forget rewrites the file under a lock.
func forgetRecentCmd(forget func(path string) error, path, label string) tea.Cmd {
	return func() tea.Msg {
		return recentForgottenMsg{path: path, label: label, err: forget(path)}
	}
}

// clearRecentCmd empties the MRU file off the Update loop, for the same reason
// as forgetRecentCmd.
func clearRecentCmd(clear func() error) tea.Cmd {
	return func() tea.Msg {
		return recentClearedMsg{err: clear()}
	}
}

func loadSessionsCmd(b launcher.Backend, slotsPath string) tea.Cmd {
	return func() tea.Msg {
		live, _ := b.Live()
		slots, _ := core.LoadSlots(slotsPath)
		return sessionsMsg{rows: buildSessionRows(live, slots, time.Now())}
	}
}

// buildSessionRows pairs each live tmux session with its slot record (if any) to
// build the "Active sessions" panel rows. Sessions created outside bridge have no
// slot, so the name column falls back to the tmux session name (slotID) to keep
// every row identifiable rather than blank.
func buildSessionRows(live []core.Session, slots []core.Slot, now time.Time) []sessionRow {
	bySlot := make(map[string]core.Slot, len(slots))
	for _, s := range slots {
		bySlot[s.ID] = s
	}
	rows := make([]sessionRow, 0, len(live))
	for _, s := range live {
		row := sessionRow{
			slotID:       s.SlotID,
			state:        s.State,
			lastAccessed: lastAccessedFor(s, now),
		}
		if sl, ok := bySlot[s.SlotID]; ok {
			row.repoLabel = sl.Repo
			row.worktree = sl.Worktree
			row.agent = sl.Agent
		} else {
			row.repoLabel = s.SlotID
		}
		rows = append(rows, row)
	}
	return rows
}

func loadRemoteCmd(cachePath string) tea.Cmd {
	return func() tea.Msg {
		c, err := forge.ReadRepoCache(cachePath)
		if err != nil {
			return remoteErrMsg{err: err}
		}
		return remoteMsg{rows: remoteRows(c.Repos), archived: archivedKeys(c.Repos)}
	}
}

// remoteRows builds sorted, ↓-prefixed picker rows from forge repo refs.
func remoteRows(refs []forge.RepoRef) []repoRow {
	rows := make([]repoRow, 0, len(refs))
	for i := range refs {
		ref := refs[i]
		if ref.Archived {
			// Never offer an archived repo as clone-on-select; it only feeds
			// archivedKeys.
			continue
		}
		rows = append(rows, repoRow{label: "↓ " + remoteLabel(ref), remote: &ref})
	}
	sortRepoRows(rows)
	return rows
}

// archivedKeys returns the refKey identity of every archived ref, which the
// picker subtracts from its rows. Nil when nothing is archived, so an
// environment without archived repos carries no state at all.
func archivedKeys(refs []forge.RepoRef) map[string]bool {
	var out map[string]bool
	for _, r := range refs {
		if !r.Archived {
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[refKey(r)] = true
	}
	return out
}

// registerSlotCmd records a launched session in the slot registry so the
// dashboard, `bridge sessions`, and `slots prune` can associate the worktree
// with its tmux session. Best-effort, matching the open path (non-fatal).
func registerSlotCmd(slotsPath string, slot core.Slot) tea.Cmd {
	return func() tea.Msg {
		_ = core.UpsertSlot(slotsPath, slot) // best-effort, matches the open path (non-fatal)
		return slotRegisteredMsg{}
	}
}

func loadDashRowsCmd(b launcher.Backend, repo core.Repo, slotsPath string) tea.Cmd {
	return func() tea.Msg {
		wts, _ := worktree.List(worktree.ExecRunner{}, repo.Path)
		primary, _ := worktree.Primary(worktree.ExecRunner{}, repo.Path)
		slots, _ := core.LoadSlots(slotsPath)
		live, _ := b.Live()
		return dashRowsMsg{rows: buildDashRows(repo, primary.Branch, wts, slots, live, time.Now())}
	}
}

// gitDirtyCmd reports modified-file count and ahead count for one worktree from
// a single `git status --porcelain=v1 --branch` call.
func gitDirtyCmd(path string) tea.Cmd {
	return func() tea.Msg {
		out, err := exec.Command("git", "-C", path, "status", "--porcelain=v1", "--branch").Output()
		if err != nil {
			return dirtyMsg{path: path, err: err}
		}
		return dirtyMsg{path: path, info: parseDirtyStatus(string(out))}
	}
}

// createWorktreeCmd resolves (creating if needed) worktree name and returns a
// dashRow to launch. label, when non-empty, overrides the session display name
// (issue launches pass "#123 [<title>]"); "" keeps the default "<repo> [<wt>]".
func createWorktreeCmd(repo core.Repo, name, label string) tea.Cmd {
	return func() tea.Msg {
		dir, _, err := worktree.Resolve(worktree.ExecRunner{}, repo.Path, name)
		if err != nil {
			return wtCreatedMsg{err: err}
		}
		return wtCreatedMsg{row: dashRow{worktree: name, branch: "worktree-" + name, path: dir, displayLabel: label, dirtyState: loadPending}}
	}
}

func cloneCmd(clone func(forge.RepoRef) (core.Repo, error), ref forge.RepoRef) tea.Cmd {
	return func() tea.Msg {
		repo, err := clone(ref)
		return cloneDoneMsg{repo: repo, err: err}
	}
}

// gitBranchesCmd lists the repo's branches (most-recent committerdate first) for
// the Branches panel, marking the current ("*") and worktree-occupied ("+")
// branches. Runs against the worktree path so "*" reflects that checkout's HEAD.
func gitBranchesCmd(path string) tea.Cmd {
	return func() tea.Msg {
		out, err := exec.Command("git", "-C", path, "branch", "--sort=-committerdate").Output()
		if err != nil {
			return branchesMsg{path: path, err: err}
		}
		return branchesMsg{path: path, branches: parseBranches(string(out))}
	}
}

// gitCommitsCmd reads the worktree HEAD's recent commits for the Recent-commits
// panel. The fixed -n cap bounds output; the view truncates to fit.
func gitCommitsCmd(path string) tea.Cmd {
	return func() tea.Msg {
		out, err := exec.Command("git", "-C", path, "log", "--format=%h%x00%s", "-n", "20").Output()
		if err != nil {
			// A repo with no commits also errors here; render it as "unavailable"
			// rather than guessing — fresh worktrees always have commits.
			return commitsMsg{path: path, err: err}
		}
		return commitsMsg{path: path, commits: parseCommits(string(out))}
	}
}

// gitStatusCmd reads the worktree's changed-file list for the Git-status panel.
// Distinct from gitDirtyCmd, which only counts files for the per-row indicator.
func gitStatusCmd(path string) tea.Cmd {
	return func() tea.Msg {
		out, err := exec.Command("git", "-C", path, "status", "--porcelain").Output()
		if err != nil {
			return statusMsg{path: path, err: err}
		}
		return statusMsg{path: path, files: parseStatusFiles(string(out))}
	}
}

// gitFetchCmd freshens the repo's remote-tracking refs so ahead/behind are
// accurate. Runs once per dashboard — worktrees of a repo share the object
// store, so one fetch updates remote refs for all of them. Non-fatal: a failed
// fetch (offline / missing credential) reports the error; the reducer keeps
// last-known state.
func gitFetchCmd(path, forgeName string) tea.Cmd {
	return func() tea.Msg {
		err := buildFetchCmd(path, forgeName, haveDirenv()).Run()
		return fetchDoneMsg{err: err}
	}
}

// buildFetchCmd assembles the `git fetch` invocation for a worktree. For forges
// that authenticate with a PAT/token (ado, github, forgejo) it runs through
// `direnv exec <path> git -c <helper> …` so the credential helper reads the
// token direnv injects from the repo's .envrc — mirroring the clone path. When
// direnv is unavailable (e.g. Windows) it runs plain git with the same helper,
// which then reads the token from the process env. It always sets
// GIT_TERMINAL_PROMPT=0 so a missing or invalid credential fails fast instead of
// leaking an interactive password prompt into the Bubble Tea UI.
func buildFetchCmd(path, forgeName string, direnvAvailable bool) *exec.Cmd {
	credArgs := gitauth.CredentialArgs(forgeName)
	gitArgs := append(credArgs, "-C", path, "fetch", "--quiet")
	var cmd *exec.Cmd
	if credArgs != nil && direnvAvailable {
		cmd = exec.Command("direnv", append([]string{"exec", path, "git"}, gitArgs...)...)
	} else {
		cmd = exec.Command("git", gitArgs...)
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd
}

// haveDirenv reports whether direnv is on PATH (required to load the per-repo
// .envrc that carries the forge token).
func haveDirenv() bool {
	_, err := exec.LookPath("direnv")
	return err == nil
}

func repoLabel(r core.Repo) string {
	switch r.Forge {
	case "github":
		vis := r.Visibility
		if vis == "" {
			vis = "-"
		}
		return "github/" + vis + "/" + r.Name
	case "forgejo":
		return "forgejo/" + r.Name
	default:
		if r.Owner != "" {
			return r.Forge + "/" + r.Owner + "/" + r.Name
		}
		return r.Forge + "/" + r.Name
	}
}

func remoteLabel(r forge.RepoRef) string {
	if r.Forge == "github" {
		vis := r.Visibility
		if vis == "" {
			vis = "-"
		}
		return "github/" + vis + "/" + r.Name
	}
	if r.Owner != "" {
		return r.Forge + "/" + r.Owner + "/" + r.Name
	}
	return r.Forge + "/" + r.Name
}

// rowForgeKey returns a stable key and forge/owner/name for a picker row.
// Returns ok=false when the row lacks identifiers needed for issue loading.
func rowForgeKey(r repoRow) (key, forgeName, owner, name string, ok bool) {
	if r.remote != nil {
		if r.remote.Forge == "" || r.remote.Owner == "" || r.remote.Name == "" {
			return "", "", "", "", false
		}
		return r.remote.Forge + "/" + r.remote.Owner + "/" + r.remote.Name,
			r.remote.Forge, r.remote.Owner, r.remote.Name, true
	}
	if r.repo.Forge == "" || r.repo.Owner == "" || r.repo.Name == "" {
		return "", "", "", "", false
	}
	return r.repo.Forge + "/" + r.repo.Owner + "/" + r.repo.Name,
		r.repo.Forge, r.repo.Owner, r.repo.Name, true
}

const issueCacheTTL = 10 * time.Minute

// issueCacheFile is the per-repo cache path for forge/owner/repo, or "" when
// caching is disabled.
func issueCacheFile(cfg Config, forgeName, owner, repo string) string {
	if cfg.IssueCacheDir == "" {
		return ""
	}
	return filepath.Join(cfg.IssueCacheDir, forgeName+"_"+owner+"_"+repo+".json")
}

// fetchIssuesCached returns a repo's open issues, reading the per-repo cache
// first and refreshing via FetchIssues only when the cache is missing or stale.
// Degrades gracefully: a cache miss with no FetchIssues yields the (empty)
// cached slice; a fetch error falls back to the last cached slice.
func fetchIssuesCached(cfg Config, forgeName, owner, repo string) []forge.Issue {
	cacheFile := issueCacheFile(cfg, forgeName, owner, repo)
	var cached forge.IssueCache
	if cacheFile != "" {
		cached, _ = forge.ReadIssueCache(cacheFile)
		if !cached.UpdatedAt.IsZero() && !cached.IsStale(issueCacheTTL) {
			return cached.Issues
		}
	}
	if cfg.FetchIssues == nil {
		return cached.Issues
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	issues, err := cfg.FetchIssues(ctx, forgeName, owner, repo)
	if err != nil {
		return cached.Issues
	}
	if cacheFile != "" {
		_ = forge.WriteIssueCache(cacheFile, forge.IssueCache{UpdatedAt: time.Now(), Issues: issues})
	}
	return issues
}

// loadIssueCountCmd loads a repo's open-issue count for a picker row.
func loadIssueCountCmd(cfg Config, key, forgeName, owner, repo string) tea.Cmd {
	return func() tea.Msg {
		return issueCountMsg{key: key, count: len(fetchIssuesCached(cfg, forgeName, owner, repo))}
	}
}

// loadRepoIssuesCmd loads the full open-issue list for the dashboard repo.
func loadRepoIssuesCmd(cfg Config, forgeName, owner, repo string) tea.Cmd {
	return func() tea.Msg {
		return repoIssuesMsg{issues: fetchIssuesCached(cfg, forgeName, owner, repo)}
	}
}

// refreshRemoteCmd re-queries the forge via the injected FetchRemote callback
// and rebuilds the ↓-prefixed remote rows. When FetchRemote is nil (callback
// not wired), it falls back to re-reading the on-disk cache.
func (m Model) refreshRemoteCmd() tea.Cmd {
	if m.cfg.FetchRemote == nil {
		return loadRemoteCmd(m.cfg.RemoteCache)
	}
	fetch := m.cfg.FetchRemote
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		refs, err := fetch(ctx)
		if err != nil {
			// Refresh returns partial refs alongside the first error when one
			// forge fails but others succeed; keep those fresh rows.
			return remoteErrMsg{err: err, rows: remoteRows(refs), archived: archivedKeys(refs)}
		}
		return remoteMsg{rows: remoteRows(refs), archived: archivedKeys(refs)}
	}
}

// createRepoCmd runs the injected CreateRepo callback off the Update loop for
// the modal's selected name + forge×visibility choice.
func (m Model) createRepoCmd() tea.Cmd {
	create := m.cfg.CreateRepo
	ch := repoForgeChoices[m.repoModal.sel]
	name := strings.TrimSpace(m.repoModal.name)
	return func() tea.Msg {
		repo, err := create(name, ch.forge, ch.private)
		return repoCreatedMsg{repo: repo, err: err}
	}
}
