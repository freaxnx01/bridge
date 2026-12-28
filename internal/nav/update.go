package nav

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/freaxnx01/bridge/internal/agents"
	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/launcher"
	"github.com/freaxnx01/bridge/internal/worktree"
)

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case reposMsg:
		m.localRepos = msg.rows
		m = m.normalizeForgeFilter()
		return m, m.issueCountCmds(msg.rows)
	case recentMsg:
		m.mruPaths = msg.paths
		return m, nil
	case recentForgottenMsg:
		if msg.err != nil {
			m.setStatusError("forget recent failed: " + msg.err.Error())
			return m, nil // the file is unchanged, so mruPaths must stay as it is
		}
		kept := make([]string, 0, len(m.mruPaths))
		for _, p := range m.mruPaths {
			if p != msg.path {
				kept = append(kept, p)
			}
		}
		m.mruPaths = kept
		m.recentSel = clampInt(m.recentSel, 0, len(m.recentRepos())-1)
		m.setStatusInfo("forgot " + msg.label)
		return m.leaveEmptyRecent(), nil
	case recentClearedMsg:
		if msg.err != nil {
			m.setStatusError("clear recent failed: " + msg.err.Error())
			return m, nil // ditto: nothing was written, so the list stands
		}
		m.mruPaths = nil
		m.recentSel = 0
		m.setStatusInfo("recent list cleared")
		return m.leaveEmptyRecent(), nil
	case sessionsMsg:
		m.sessions = msg.rows
		return m, nil
	case remoteMsg:
		m.remoteRepos = msg.rows
		m.archived = msg.archived
		m.remoteState = loadOK
		m.remoteAuth = "" // every forge answered: a token fixed since the last try stops being flagged
		m = m.normalizeForgeFilter()
		m = m.clampPickerCursors()
		return m, m.issueCountCmds(msg.rows)
	case remoteErrMsg:
		// A rejected token is not an outage: the Repos title says which one,
		// whether or not other forges answered.
		m.remoteAuth = authNotice(msg.err)
		if len(msg.rows) > 0 {
			// Partial success: at least one forge loaded. Show the fresh rows
			// rather than discarding them; the cache would only be staler.
			m.remoteRepos = msg.rows
			m.archived = msg.archived
			m.remoteState = loadPartial
			m = m.normalizeForgeFilter()
			m = m.clampPickerCursors()
			return m, m.issueCountCmds(msg.rows)
		}
		// remoteState alone reports this: the Repos panel title renders
		// "remote unavailable (cached rows shown)" from it. Routing the same
		// words through m.status too would print them twice and, since a notice
		// displaces the hint line, cost the picker every key hint on the first
		// screen of an offline start — with no clear point, as a later
		// successful remoteMsg does not reset the status.
		m.remoteState = loadErr
		return m, nil

	case dashRowsMsg:
		m.dashRows = msg.rows
		if m.dashSel >= len(m.dashRows) {
			m.dashSel = 0
		}
		m.details = map[string]*worktreeDetails{} // fresh rows -> reload panels
		m, detailCmd := m.ensureDetails()
		return m, tea.Batch(m.dirtyCmds(), detailCmd, gitFetchCmd(m.repo.Path, m.repo.Forge))
	case fetchDoneMsg:
		if msg.err != nil {
			return m, nil // offline / fetch failed: keep last-known status
		}
		return m, m.dirtyCmds() // re-read status against the now-fresh remote refs
	case dirtyMsg:
		for i := range m.dashRows {
			if m.dashRows[i].path == msg.path {
				if msg.err != nil {
					m.dashRows[i].dirtyState = loadErr
				} else {
					m.dashRows[i].dirty = msg.info
					m.dashRows[i].dirtyState = loadOK
				}
			}
		}
		return m, nil
	case branchesMsg:
		if d := m.details[msg.path]; d != nil {
			if msg.err != nil {
				d.branchesState = loadErr
			} else {
				d.branches = msg.branches
				d.branchesState = loadOK
			}
		}
		return m, nil
	case commitsMsg:
		if d := m.details[msg.path]; d != nil {
			if msg.err != nil {
				d.commitsState = loadErr
			} else {
				d.commits = msg.commits
				d.commitsState = loadOK
			}
		}
		return m, nil
	case statusMsg:
		if d := m.details[msg.path]; d != nil {
			if msg.err != nil {
				d.statusState = loadErr
			} else {
				d.status = msg.files
				d.statusState = loadOK
			}
		}
		return m, nil

	case cloneDoneMsg:
		if msg.err != nil {
			m.setStatusError("clone failed: " + msg.err.Error())
			return m, nil
		}
		return m.enterDash(msg.repo)
	case wtCreatedMsg:
		if msg.err != nil {
			if m.modal != nil {
				m.modal.err = worktreeErrMessage(msg.err)
			} else {
				m.setStatusError("worktree create failed: " + msg.err.Error())
			}
			return m, nil
		}
		m.modal = nil
		return m.launchRow(msg.row)
	case repoCreatedMsg:
		if msg.err != nil {
			if m.repoModal != nil {
				m.repoModal.creating = false
				m.repoModal.err = msg.err.Error()
			}
			return m, nil
		}
		m.repoModal = nil
		return m.enterDash(msg.repo)
	case execDoneMsg:
		// Returned from a detached tmux attach/launch, or from a backend that
		// does its work when the plan runs (Herdr). For the latter this is the
		// only place a launch failure can surface: Update built the plan long
		// before it executed, so nothing was returned to report there.
		if msg.err != nil {
			m.setStatusError(msg.err.Error())
		} else {
			// Clear any earlier failure: a retry that succeeded must not leave
			// the previous error sitting on screen contradicting it.
			m.clearStatus()
		}
		// Refresh the screen we're on.
		if m.screen == screenDash {
			return m, loadDashRowsCmd(m.cfg.Backend, m.repo, m.cfg.SlotsPath)
		}
		return m, loadSessionsCmd(m.cfg.Backend, m.cfg.SlotsPath)
	case slotRegisteredMsg:
		return m, nil

	case issueCountMsg:
		for i := range m.localRepos {
			if k, _, _, _, ok := rowForgeKey(m.localRepos[i]); ok && k == msg.key {
				m.localRepos[i].issueCount = msg.count
				m.localRepos[i].issueState = loadOK
			}
		}
		for i := range m.remoteRepos {
			if k, _, _, _, ok := rowForgeKey(m.remoteRepos[i]); ok && k == msg.key {
				m.remoteRepos[i].issueCount = msg.count
				m.remoteRepos[i].issueState = loadOK
			}
		}
		return m, nil
	case repoIssuesMsg:
		m.issues = make([]issueRow, 0, len(msg.issues))
		for _, is := range msg.issues {
			m.issues = append(m.issues, issueRow{number: is.Number, title: is.Title})
		}
		m.issuesState = loadOK
		if m.issueSel >= len(m.issues) {
			m.issueSel = 0
		}
		return m, nil
	case notesMsg:
		m.notes = msg.notes
		m.notesState = loadOK
		m.ideasScroll = 0
		m.todosScroll = 0
		return m, nil

	case overviewMsg:
		m.overview = msg.snap
		m.overviewState = loadOK
		if m.ovRankedSel >= len(m.overview.Ranked) {
			m.ovRankedSel = 0
		}
		if m.ovInboxSel >= len(m.overview.Inbox) {
			m.ovInboxSel = 0
		}
		return m, nil
	case overviewErrMsg:
		m.overviewState = loadErr
		m.setStatusError("overview unavailable: " + msg.err.Error())
		return m, nil
	case agentsMsg:
		m.agents = msg.rows
		m.agentsState = loadOK
		m.agentsUnavailable = false
		if m.agentsSel >= len(m.agents) {
			m.agentsSel = 0
		}
		return m, nil
	case agentsErrMsg:
		m.agentsState = loadErr
		m.agentsUnavailable = msg.unavailable
		if !msg.unavailable && msg.err != nil {
			m.setStatusError("agents unavailable: " + msg.err.Error())
		}
		return m, nil

	case tea.KeyMsg:
		if m.cfg.DebugKeys != "" {
			logKey(m.cfg.DebugKeys, msg)
		}
		// A notice is seen once: any keypress gives the hint line back, esc and
		// selection moves included. This runs before the handlers so a notice the
		// key itself produces (overview enter, "cloning …", a launch error) is set
		// afterwards and survives until the next key. The key is not swallowed.
		// The severity goes with it: #287 added the kind so an error reads as
		// an error, not so it outlives the keypress — a notice kept until it is
		// acknowledged is still not implemented.
		m.clearStatus()
		if m.screen == screenOverview {
			if msg.String() == "q" || msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			return m.updateOverviewKeys(msg)
		}
		if m.screen == screenAgents {
			if msg.String() == "q" || msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			return m.updateAgentsKeys(msg)
		}
		// Legend overlay: ? toggles it on picker/dashboard, ahead of the
		// picker/dash key routing below so it works even while the picker
		// filter input is focused (repo labels never contain "?", so a global
		// intercept costs nothing; the toggle above already handles "?" while
		// open, so it never reaches the switch below). While open, esc/q
		// close it, ctrl+c still quits, and every other key is swallowed so
		// nothing leaks through to the underlying screen. An armed
		// clear-all prompt wins: there "?" cancels like any other key.
		if k := msg.String(); k == "?" && !m.confirmClearRecent && (m.screen == screenPicker || m.screen == screenDash) {
			m.showLegend = !m.showLegend
			return m, nil
		}
		if m.showLegend {
			switch msg.String() {
			case "ctrl+c":
				return m, tea.Quit
			case "esc", "q":
				m.showLegend = false
			}
			return m, nil
		}
		if m.screen == screenPicker {
			return m.updatePicker(msg)
		}
		return m.updateDash(msg)
	}
	// spinner.TickMsg flows here; forward it.
	var cmd tea.Cmd
	m.spin, cmd = m.spin.Update(msg)
	return m, cmd
}

// authNotice renders the forges that rejected their token out of a refresh
// error: the first one in full — it already names the forge, the owner, the
// host and the .envrc to fix — and a count of the rest, so the notice stays
// one line whatever went wrong. An error no forge rejected a token for (an
// outage, an unreadable root) yields "", leaving the generic title in place.
func authNotice(err error) string {
	failures := forge.AuthFailures(err)
	if len(failures) == 0 {
		return ""
	}
	notice := failures[0].Error()
	if rest := len(failures) - 1; rest > 0 {
		notice += fmt.Sprintf(" (+%d more)", rest)
	}
	return notice
}

// dirtyCmds fires a gitDirty Cmd per dashboard row.
func (m Model) dirtyCmds() tea.Cmd {
	cmds := make([]tea.Cmd, 0, len(m.dashRows))
	for _, r := range m.dashRows {
		cmds = append(cmds, gitDirtyCmd(r.path))
	}
	return tea.Batch(cmds...)
}

// visibleRepos is the filtered local+remote row list shown in the picker.
// Remote rows already cloned locally are dropped so a repo isn't listed twice;
// rows from different owners that share a name are owner-qualified so they're
// not mistaken for duplicates.
func (m Model) visibleRepos() []repoRow {
	all := append([]repoRow{}, m.localRepos...)
	all = append(all, dedupRemoteRows(m.localRepos, m.remoteRepos)...)
	all = disambiguateOwners(all)
	if !m.showArchived && len(m.archived) > 0 {
		kept := make([]repoRow, 0, len(all))
		for _, r := range all {
			if m.archived[repoRowKey(r)] {
				continue
			}
			kept = append(kept, r)
		}
		all = kept
	}
	if m.forgeFilter != "" {
		scoped := make([]repoRow, 0, len(all))
		for _, r := range all {
			if matchesForge(r, m.forgeFilter) {
				scoped = append(scoped, r)
			}
		}
		all = scoped
	}
	return filterRepos(all, m.filter.Value())
}

// presentForges returns the forge subfilter options for the forges that have at
// least one repo in the current local+remote rows, in canonical display order
// (GitHub, GitLab, Forgejo, ADO). Environment-driven: an option appears only when
// a matching repo is present, so empty forges never show.
func (m Model) presentForges() []forgeOpt {
	present := map[string]bool{}
	mark := func(rows []repoRow) {
		for _, r := range rows {
			if forge, _, _, _ := rowParts(r); forge != "" {
				present[forge] = true
			}
		}
	}
	mark(m.localRepos)
	mark(m.remoteRepos)
	out := make([]forgeOpt, 0, len(forgeOptOrder))
	for _, o := range forgeOptOrder {
		if present[o.key] {
			out = append(out, o)
		}
	}
	return out
}

// forgeSubfilterVisible reports whether the forge subfilter bar shows and ctrl+f
// does anything: only when more than one forge is present.
func (m Model) forgeSubfilterVisible() bool {
	return len(m.presentForges()) > 1
}

// cycleForge advances the forge subfilter by dir over [All, ...presentForges()]
// with wrap-around, where All is the empty key. A no-op when one forge or fewer is
// present (nothing to cycle). Modeled on cycledDashFocus / cyclePickerFocus.
func (m Model) cycleForge(dir int) Model {
	present := m.presentForges()
	if len(present) <= 1 {
		return m
	}
	keys := make([]string, 0, len(present)+1)
	keys = append(keys, "") // All
	for _, o := range present {
		keys = append(keys, o.key)
	}
	idx := 0
	for i, k := range keys {
		if k == m.forgeFilter {
			idx = i
			break
		}
	}
	idx = ((idx+dir)%len(keys) + len(keys)) % len(keys)
	m.forgeFilter = keys[idx]
	return m
}

// normalizeForgeFilter clears the forge subfilter back to All when the active
// forge is no longer present in the current rows (e.g. a remote refresh dropped
// the last repo of that forge), so the list never appears mysteriously empty.
// A command (mutates forgeFilter); called from the Update handlers that reassign
// the row slices, never from the pure query helpers.
func (m Model) normalizeForgeFilter() Model {
	if m.forgeFilter == "" {
		return m
	}
	for _, o := range m.presentForges() {
		if o.key == m.forgeFilter {
			return m
		}
	}
	m.forgeFilter = ""
	return m
}

// recentRepos returns up to 5 most-recently-used local repos, most-recent-first,
// resolved from m.mruPaths against m.localRepos by path. Unresolved paths (repo
// moved/deleted) are skipped so every entry is openable. Computed on demand so it
// tracks localRepos (including async issue counts), mirroring visibleRepos.
func (m Model) recentRepos() []repoRow {
	const maxRecent = 5
	if len(m.mruPaths) == 0 {
		return nil
	}
	byPath := make(map[string]repoRow, len(m.localRepos))
	for _, r := range m.localRepos {
		byPath[r.repo.Path] = r
	}
	out := make([]repoRow, 0, maxRecent)
	for _, p := range m.mruPaths {
		if r, ok := byPath[p]; ok {
			if !m.showArchived && m.archived[repoRowKey(r)] {
				continue
			}
			out = append(out, r)
			if len(out) == maxRecent {
				break
			}
		}
	}
	return out
}

// clampPickerCursors keeps both picker cursors inside their lists after the
// remote cache arrives: its archived set can hide the row under either one.
func (m Model) clampPickerCursors() Model {
	m.pickerSel = clampInt(m.pickerSel, 0, len(m.visibleRepos())-1)
	m.recentSel = clampInt(m.recentSel, 0, len(m.recentRepos())-1)
	return m
}

// recentVisible reports whether the Recent section shows: only with an empty
// filter and at least one resolved recent repo. Also gates the focusRecent cycle.
func (m Model) recentVisible() bool {
	return m.filter.Value() == "" && len(m.recentRepos()) > 0
}

// leaveEmptyRecent hands focus back to the filter once the Recent section has
// no rows left to hold the cursor, so forgetting the last entry never parks it
// on a section that is no longer drawn.
func (m Model) leaveEmptyRecent() Model {
	if m.pickerFocus != focusRecent || m.recentVisible() {
		return m
	}
	m.confirmClearRecent = false // nothing left to clear
	m.pickerFocus = focusFilter
	m.filter.Focus()
	return m
}

func (m Model) updatePicker(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.repoModal != nil {
		return m.updateRepoModal(msg)
	}
	if m.confirmClearRecent {
		// Ahead of the picker-global switch below: while the prompt is up,
		// q/esc/ctrl+c mean "cancel", not "quit". Every key is swallowed, so a
		// stray navigation key cancels without also moving the cursor.
		m.confirmClearRecent = false
		if msg.String() == "y" && m.cfg.ClearRecent != nil {
			return m, clearRecentCmd(m.cfg.ClearRecent)
		}
		return m, nil
	}
	switch msg.String() {
	case "q":
		if m.pickerFocus != focusFilter {
			return m, tea.Quit
		}
		// fallthrough to filter editing for 'q' typed into the filter
	case "esc", "ctrl+c":
		// Clear a set filter before quitting: the value survives a trip
		// through a second screen (nothing on those return paths touches
		// m.filter), and backspacing it away is the slow way. Raw != ""
		// on purpose: a whitespace-only value leaves the list unfiltered
		// but hides Recent (recentVisible above), so the key must rescue
		// that state too rather than quit out of it. A second press quits;
		// q still quits on the first press from a non-filter focus. The
		// forge subfilter is deliberately independent and stays put.
		if m.filter.Value() != "" {
			m.filter.SetValue("")
			m.pickerSel = 0
			return m, nil
		}
		return m, tea.Quit
	case "tab":
		return m.cyclePickerFocus(), nil
	case "shift+tab":
		return m.cyclePickerFocusBack(), nil
	case "ctrl+f":
		m = m.cycleForge(1)
		m.pickerSel = clampInt(m.pickerSel, 0, len(m.visibleRepos())-1)
		return m, nil
	case "ctrl+a":
		// Picker-global like ctrl+f: the picker opens with the filter focused,
		// where a bare letter key would be typed instead of bound. With nothing
		// archived it falls through, so the filter keeps it as line-start.
		if len(m.archived) > 0 {
			m.showArchived = !m.showArchived
			m = m.clampPickerCursors()
			return m, nil
		}
	case "ctrl+r":
		// Picker-global twin of the focusList 'r' below, so refresh is reachable
		// from focusFilter — where the picker starts and a bare 'r' has to stay
		// typeable for filtering.
		m.remoteState = loadPending
		m.remoteAuth = ""
		return m, m.refreshRemoteCmd()
	}

	if m.pickerFocus == focusSessions {
		switch msg.String() {
		case "up", "k":
			if m.sessionSel > 0 {
				m.sessionSel--
			}
		case "down", "j":
			if m.sessionSel < len(m.sessions)-1 {
				m.sessionSel++
			} else {
				m.pickerFocus = focusFilter
				m.filter.Focus()
			}
		case "g", "home":
			m.sessionSel = 0
		case "G", "end":
			if len(m.sessions) > 0 {
				m.sessionSel = len(m.sessions) - 1
			}
		case "/":
			m.pickerFocus = focusFilter
			m.filter.Focus()
		case "enter":
			if m.sessionSel >= 0 && m.sessionSel < len(m.sessions) {
				if sl := m.sessions[m.sessionSel].slotID; sl != "" {
					plan, err := m.cfg.Backend.Attach(sl)
					if err != nil {
						m.setStatusError(err.Error())
						return m, nil
					}
					return m, runPlanCmd(plan)
				}
			}
		}
		return m, nil
	}

	if m.pickerFocus == focusRecent {
		rows := m.recentRepos()
		if !m.recentVisible() || len(rows) == 0 {
			// section vanished (filter set / repos changed): fall back to filter.
			m.pickerFocus = focusFilter
			m.filter.Focus()
			return m, nil
		}
		switch msg.String() {
		case "up", "k":
			if m.recentSel <= 0 {
				m.pickerFocus = focusFilter
				m.filter.Focus()
			} else {
				m.recentSel--
			}
		case "down", "j":
			if m.recentSel < len(rows)-1 {
				m.recentSel++
			} else {
				m.pickerFocus = focusList
				m.pickerSel = 0
			}
		case "home", "g":
			m.recentSel = 0
		case "end", "G":
			m.recentSel = len(rows) - 1
		case "/":
			m.pickerFocus = focusFilter
			m.filter.Focus()
		case "x", "delete":
			if m.cfg.ForgetRecent == nil {
				return m, nil
			}
			row := rows[clampInt(m.recentSel, 0, len(rows)-1)]
			return m, forgetRecentCmd(m.cfg.ForgetRecent, row.repo.Path, row.label)
		case "X":
			// Clearing the whole list cannot be undone, so X only arms the
			// prompt; forgetting a single entry needs no confirmation because
			// opening that repo again brings it straight back.
			if m.cfg.ClearRecent != nil {
				m.confirmClearRecent = true
			}
			return m, nil
		case "enter":
			m.recentSel = clampInt(m.recentSel, 0, len(rows)-1)
			return m.openRepoRow(rows[m.recentSel])
		}
		return m, nil
	}

	if m.pickerFocus == focusFilter {
		switch msg.Type {
		case tea.KeyCtrlN:
			if m.cfg.CreateRepo != nil {
				m.pickerFocus = focusList
				m.filter.Blur()
				m.repoModal = &newRepoModal{}
			}
			return m, nil
		case tea.KeyUp:
			if len(m.sessions) > 0 {
				m.pickerFocus = focusSessions
				m.filter.Blur()
				m.sessionSel = len(m.sessions) - 1
				return m, nil
			}
		case tea.KeyDown:
			m.filter.Blur()
			if m.recentVisible() {
				m.pickerFocus = focusRecent
				m.recentSel = 0
			} else {
				m.pickerFocus = focusList
				m.pickerSel = 0
			}
			return m, nil
		case tea.KeyEnter:
			if rows := m.visibleRepos(); len(rows) == 1 {
				return m.openRepoRow(rows[0])
			}
			m.pickerFocus = focusList
			m.filter.Blur()
			return m, nil
		case tea.KeyHome, tea.KeyPgUp:
			// Home/PgUp from the filter jump into the list at the top.
			m.pickerFocus = focusList
			m.filter.Blur()
			m.pickerSel = 0
			return m, nil
		case tea.KeyEnd:
			m.pickerFocus = focusList
			m.filter.Blur()
			if n := len(m.visibleRepos()); n > 0 {
				m.pickerSel = n - 1
			}
			return m, nil
		case tea.KeyPgDown:
			m.pickerFocus = focusList
			m.filter.Blur()
			m.pickerSel = clampInt(m.listPage(), 0, len(m.visibleRepos())-1)
			return m, nil
		}
		var cmd tea.Cmd
		m.filter, cmd = m.filter.Update(msg)
		m.pickerSel = 0
		return m, cmd
	}

	// focusList
	rows := m.visibleRepos()
	switch msg.String() {
	case "up", "k":
		if m.pickerSel <= 0 {
			if m.recentVisible() {
				m.pickerFocus = focusRecent
				m.recentSel = len(m.recentRepos()) - 1
			} else {
				m.pickerFocus = focusFilter
				m.filter.Focus()
			}
			return m, nil
		}
		m.pickerSel--
	case "down", "j":
		if m.pickerSel < len(rows)-1 {
			m.pickerSel++
		}
	case "home", "g":
		m.pickerSel = 0
	case "end", "G":
		if len(rows) > 0 {
			m.pickerSel = len(rows) - 1
		}
	case "pgup", "ctrl+u":
		m.pickerSel = clampInt(m.pickerSel-m.listPage(), 0, len(rows)-1)
	case "pgdown", "ctrl+d":
		m.pickerSel = clampInt(m.pickerSel+m.listPage(), 0, len(rows)-1)
	case "/":
		m.pickerFocus = focusFilter
		m.filter.Focus()
	case "r":
		m.remoteState = loadPending
		m.remoteAuth = ""
		return m, m.refreshRemoteCmd()
	case "ctrl+n":
		if m.cfg.CreateRepo != nil {
			m.repoModal = &newRepoModal{}
		}
	case "o":
		if m.cfg.BuildOverview == nil {
			return m, nil
		}
		m.screen = screenOverview
		m.overviewState = loadPending
		m.ovFocus = ovRankedPane
		m.ovRankedSel = 0
		m.ovInboxSel = 0
		return m, m.buildOverviewCmd()
	case "a":
		m.screen = screenAgents
		m.agentsState = loadPending
		m.agentsSel = 0
		return m, loadAgentsCmd()
	case "enter":
		if len(rows) == 0 {
			return m, nil
		}
		return m.openRepoRow(rows[m.pickerSel])
	}
	return m, nil
}

func (m Model) updateDash(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Modal captures keys first.
	if m.modal != nil {
		return m.updateModal(msg)
	}
	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit
	case "esc":
		m.screen = screenPicker
		m.pickerFocus = focusList
		return m, loadSessionsCmd(m.cfg.Backend, m.cfg.SlotsPath)
	case "tab":
		return m.cycledDashFocus(1), nil
	case "shift+tab":
		return m.cycledDashFocus(-1), nil
	}
	switch m.dashFocus {
	case dashFocusIssues:
		return m.updateDashIssues(msg)
	case dashFocusIdeas:
		return m.updateDashIdeas(msg)
	case dashFocusTodos:
		return m.updateDashTodos(msg)
	}
	return m.updateDashWorktrees(msg)
}

// updateDashWorktrees handles keys when the worktree list (left pane) is focused.
func (m Model) updateDashWorktrees(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if n := len(m.dashRows) + 1; n > 0 { // +1 for the "+ create" row
			m.dashSel = (m.dashSel + n - 1) % n
		}
	case "down", "j":
		if n := len(m.dashRows) + 1; n > 0 {
			m.dashSel = (m.dashSel + 1) % n
		}
	case "home", "g":
		m.dashSel = 0
	case "end", "G":
		m.dashSel = len(m.dashRows)
	case "pgup", "ctrl+u":
		m.dashSel = clampInt(m.dashSel-m.listPage(), 0, len(m.dashRows))
	case "pgdown", "ctrl+d":
		m.dashSel = clampInt(m.dashSel+m.listPage(), 0, len(m.dashRows))
	case "n":
		m.modal = &newWorktreeModal{}
		return m, nil
	case "enter":
		// The last selectable index is the "+ create" row.
		if m.dashSel == len(m.dashRows) {
			m.modal = &newWorktreeModal{}
			return m, nil
		}
		if m.dashSel < len(m.dashRows) {
			return m.launchRow(m.dashRows[m.dashSel])
		}
	}
	return m.ensureDetails()
}

// updateDashIssues handles keys when the open-issues pane (right) is focused.
// Enter creates a worktree named after the issue and launches a session in it.
func (m Model) updateDashIssues(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.issueSel > 0 {
			m.issueSel--
		}
	case "down", "j":
		if m.issueSel < len(m.issues)-1 {
			m.issueSel++
		}
	case "home", "g":
		m.issueSel = 0
	case "end", "G":
		if len(m.issues) > 0 {
			m.issueSel = len(m.issues) - 1
		}
	case "pgup", "ctrl+u":
		m.issueSel = clampInt(m.issueSel-m.listPage(), 0, len(m.issues)-1)
	case "pgdown", "ctrl+d":
		m.issueSel = clampInt(m.issueSel+m.listPage(), 0, len(m.issues)-1)
	case "enter":
		if m.issueSel >= 0 && m.issueSel < len(m.issues) {
			return m.launchIssue(m.issues[m.issueSel])
		}
	}
	return m, nil
}

// dashPaneCycle is the fixed order the dashboard's Tab key rotates through:
// the worktree list, then the three always-visible backlog panes. The backlog
// panes are always shown (with placeholders when empty), so Tab stops on every
// one regardless of content.
func (m Model) dashPaneCycle() []dashFocus {
	return []dashFocus{dashFocusWorktrees, dashFocusIssues, dashFocusIdeas, dashFocusTodos}
}

// cycledDashFocus advances (dir +1) or reverses (dir -1) the dashboard focus
// through dashPaneCycle, wrapping around, and seeds the landed pane's selection.
func (m Model) cycledDashFocus(dir int) Model {
	cycle := m.dashPaneCycle()
	idx := 0
	for i, f := range cycle {
		if f == m.dashFocus {
			idx = i
			break
		}
	}
	idx = ((idx+dir)%len(cycle) + len(cycle)) % len(cycle)
	m.dashFocus = cycle[idx]
	switch m.dashFocus {
	case dashFocusIssues:
		m.issueSel = clampInt(m.issueSel, 0, len(m.issues)-1)
	case dashFocusIdeas:
		m.ideasScroll = clampInt(m.ideasScroll, 0, max(0, noteLineCount(m.ideaNote())-1))
	case dashFocusTodos:
		m.todosScroll = clampInt(m.todosScroll, 0, max(0, noteLineCount(m.todoNote())-1))
	}
	return m
}

// updateDashIdeas handles scrolling when the Ideas pane holds focus.
func (m Model) updateDashIdeas(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.ideasScroll = scrollByKey(msg, m.ideasScroll, noteLineCount(m.ideaNote()), m.listPage())
	return m, nil
}

// updateDashTodos handles scrolling when the Todos pane holds focus.
func (m Model) updateDashTodos(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.todosScroll = scrollByKey(msg, m.todosScroll, noteLineCount(m.todoNote()), m.listPage())
	return m, nil
}

// scrollByKey maps a scroll key to a new top-line offset, clamped to [0, total-1].
// page is the PgUp/PgDown step. total is the owning file's display-line count.
func scrollByKey(msg tea.KeyMsg, scroll, total, page int) int {
	switch msg.String() {
	case "up", "k":
		scroll--
	case "down", "j":
		scroll++
	case "home", "g":
		scroll = 0
	case "end", "G":
		scroll = total
	case "pgup", "ctrl+u":
		scroll -= page
	case "pgdown", "ctrl+d":
		scroll += page
	}
	return clampInt(scroll, 0, max(0, total-1))
}

// launchIssue creates (or resolves) a worktree named after the issue and
// launches a session in it, labelled "#<num> [<short title>]".
func (m Model) launchIssue(ir issueRow) (tea.Model, tea.Cmd) {
	wt, label := issueWorktreeName(ir.number, ir.title)
	m.setStatusInfo(fmt.Sprintf("creating worktree for #%d…", ir.number))
	return m, createWorktreeCmd(m.repo, wt, label)
}

func (m Model) updateModal(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.modal = nil
		return m, nil
	case tea.KeyEnter:
		name := strings.TrimSpace(m.modal.name)
		if name == "" {
			m.modal.err = "name required"
			return m, nil
		}
		return m, createWorktreeCmd(m.repo, name, "")
	case tea.KeyBackspace:
		if r := []rune(m.modal.name); len(r) > 0 {
			m.modal.name = string(r[:len(r)-1])
		}
		return m, nil
	case tea.KeyRunes:
		m.modal.name += string(msg.Runes)
		return m, nil
	}
	return m, nil
}

func (m Model) updateRepoModal(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.repoModal.creating {
		return m, nil // ignore keys while the create is in flight
	}
	if m.repoModal.step == repoModalName {
		switch msg.Type {
		case tea.KeyEsc:
			m.repoModal = nil
		case tea.KeyEnter:
			if strings.TrimSpace(m.repoModal.name) == "" {
				m.repoModal.err = "name required"
			} else {
				m.repoModal.err = ""
				m.repoModal.step = repoModalForge
			}
		case tea.KeyBackspace:
			if r := []rune(m.repoModal.name); len(r) > 0 {
				m.repoModal.name = string(r[:len(r)-1])
			}
		case tea.KeyRunes:
			m.repoModal.name += string(msg.Runes)
		}
		return m, nil
	}
	// repoModalForge
	switch msg.String() {
	case "esc":
		m.repoModal.step = repoModalName
	case "up", "k":
		m.repoModal.sel = clampInt(m.repoModal.sel-1, 0, len(repoForgeChoices)-1)
	case "down", "j":
		m.repoModal.sel = clampInt(m.repoModal.sel+1, 0, len(repoForgeChoices)-1)
	case "enter":
		m.repoModal.creating = true
		m.repoModal.err = ""
		return m, m.createRepoCmd()
	}
	return m, nil
}

// enterDash switches to the dashboard for repo and loads its rows + open issues.
func (m Model) enterDash(repo core.Repo) (tea.Model, tea.Cmd) {
	m.screen = screenDash
	m.repo = repo
	m.dashSel = 0
	m.dashRows = nil
	m.dashFocus = dashFocusWorktrees
	m.issues = nil
	m.issueSel = 0
	m.notes = nil
	m.ideasScroll = 0
	m.todosScroll = 0
	m.notesState = loadPending
	m.clearStatus()
	cmds := []tea.Cmd{loadDashRowsCmd(m.cfg.Backend, repo, m.cfg.SlotsPath), loadNotesCmd(repo.Path)}
	if c := m.repoIssuesCmd(repo); c != nil {
		m.issuesState = loadPending
		cmds = append(cmds, c)
	} else {
		m.issuesState = loadOK // nothing to load: an empty, settled pane
	}
	return m, tea.Batch(cmds...)
}

// repoIssuesCmd returns a Cmd loading the repo's open issues, or nil when issue
// loading is unconfigured or the repo lacks forge identifiers.
func (m Model) repoIssuesCmd(repo core.Repo) tea.Cmd {
	if m.cfg.IssueCacheDir == "" && m.cfg.FetchIssues == nil {
		return nil
	}
	if repo.Forge == "" || repo.Owner == "" || repo.Name == "" {
		return nil
	}
	return loadRepoIssuesCmd(m.cfg, repo.Forge, repo.Owner, repo.Name)
}

// launchPlan decides attach-vs-launch for a row. For a new session it returns
// the slot to register; for an attach it returns slot == "".
func (m Model) launchPlan(row dashRow) (plan launcher.Plan, slot, agent string, err error) {
	b := m.cfg.Backend
	if row.hasSession && row.slotID != "" {
		plan, err = b.Attach(row.slotID)
		return plan, "", "", err
	}
	agent = m.cfg.DefaultAgent
	if agent == "" {
		agent = "claude"
	}
	spec, err := agents.Resolve(agent)
	if err != nil {
		return launcher.Plan{}, "", "", err
	}
	if m.cfg.NameArgs != nil {
		if na := m.cfg.NameArgs(agent, m.repo, row.worktree, row.displayLabel); len(na) > 0 {
			spec.Args = append(append([]string{}, na...), spec.Args...)
		}
	}
	if len(m.cfg.AgentArgs) > 0 {
		spec.Args = append(append([]string{}, spec.Args...), m.cfg.AgentArgs...)
	}
	slot = core.SlotID(m.repo.Name, row.worktree)
	// The backend decides whether this replaces nav's terminal (tmux nests
	// directly via `new-session -A`; $TMUX is cleared in runPlanCmd) or runs
	// out-of-band leaving nav on screen (Herdr).
	plan, err = b.Launch(slot, row.path, spec)
	if err != nil {
		return launcher.Plan{}, "", "", err
	}
	return plan, slot, agent, nil
}

// launchArgvFor returns the argv of an exec plan for a row, for tests and
// callers that assert on the tmux command line. A run plan has no argv.
func (m Model) launchArgvFor(row dashRow) ([]string, error) {
	plan, _, _, err := m.launchPlan(row)
	return plan.Argv(), err
}

func (m Model) launchRow(row dashRow) (tea.Model, tea.Cmd) {
	plan, slot, agent, err := m.launchPlan(row)
	if err != nil {
		m.setStatusError(err.Error())
		return m, nil
	}
	exe := runPlanCmd(plan)
	if slot == "" {
		return m, exe // attaching an already-registered session
	}
	reg := registerSlotCmd(m.cfg.SlotsPath, core.Slot{
		ID: slot, Repo: m.repo.Name, Worktree: row.worktree, Agent: agent, Created: time.Now().UTC(),
	})
	return m, tea.Sequence(reg, exe)
}

// tmuxUnset returns env with TMUX and TMUX_PANE removed so a child tmux command
// nests inside the current server instead of refusing to run.
func tmuxUnset(env []string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		if strings.HasPrefix(e, "TMUX=") || strings.HasPrefix(e, "TMUX_PANE=") {
			continue
		}
		out = append(out, e)
	}
	return out
}

// listPage is how many rows a PgUp/PgDown moves the selection — roughly one
// screenful, derived from the terminal height.
func (m Model) listPage() int {
	if p := m.height - 10; p > 1 {
		return p
	}
	return 1
}

// clampInt clamps v to [lo, hi]; an empty range (hi < lo) yields lo.
func clampInt(v, lo, hi int) int {
	switch {
	case hi < lo:
		return lo
	case v < lo:
		return lo
	case v > hi:
		return hi
	default:
		return v
	}
}

// cyclePickerFocus advances Tab focus: filter -> list -> sessions (when any) ->
// filter, keeping the filter's text-input focus state in sync.
func (m Model) cyclePickerFocus() Model {
	switch m.pickerFocus {
	case focusFilter:
		m.filter.Blur()
		if m.recentVisible() {
			m.pickerFocus = focusRecent
			m.recentSel = clampInt(m.recentSel, 0, len(m.recentRepos())-1)
		} else {
			m.pickerFocus = focusList
		}
	case focusRecent:
		m.pickerFocus = focusList
	case focusList:
		if len(m.sessions) > 0 {
			m.pickerFocus = focusSessions
			m.sessionSel = clampInt(m.sessionSel, 0, len(m.sessions)-1)
		} else {
			m.pickerFocus = focusFilter
			m.filter.Focus()
		}
	default: // focusSessions
		m.pickerFocus = focusFilter
		m.filter.Focus()
	}
	return m
}

// runPlanCmd turns a launcher.Plan into a tea.Cmd. An exec plan runs through
// tea.ExecProcess with $TMUX cleared, so a nested tmux attach is permitted and
// nav's terminal is handed over. A run plan executes out-of-band and nav stays
// rendered — the Herdr path, where the agent lands in its own tab.
func runPlanCmd(plan launcher.Plan) tea.Cmd {
	if run := plan.Run(); run != nil {
		return func() tea.Msg { return execDoneMsg{err: run(context.Background())} }
	}
	argv := plan.Argv()
	if len(argv) == 0 {
		return nil
	}
	c := exec.Command(argv[0], argv[1:]...)
	c.Env = tmuxUnset(os.Environ())
	return tea.ExecProcess(c, func(err error) tea.Msg { return execDoneMsg{err: err} })
}

// openRepoRow opens a picker row: clone a remote row, else enter its dashboard.
func (m Model) openRepoRow(row repoRow) (tea.Model, tea.Cmd) {
	if row.remote != nil {
		m.setStatusInfo("cloning " + row.label + "…")
		return m, cloneCmd(m.cfg.Clone, *row.remote)
	}
	return m.enterDash(row.repo)
}

// cyclePickerFocusBack reverses cyclePickerFocus (Shift+Tab):
// filter -> sessions (when any) -> list -> filter.
func (m Model) cyclePickerFocusBack() Model {
	switch m.pickerFocus {
	case focusFilter:
		m.filter.Blur()
		if len(m.sessions) > 0 {
			m.pickerFocus = focusSessions
			m.sessionSel = clampInt(m.sessionSel, 0, len(m.sessions)-1)
		} else {
			m.pickerFocus = focusList
		}
	case focusSessions:
		m.pickerFocus = focusList
	case focusList:
		if m.recentVisible() {
			m.pickerFocus = focusRecent
			m.recentSel = clampInt(m.recentSel, 0, len(m.recentRepos())-1)
		} else {
			m.pickerFocus = focusFilter
			m.filter.Focus()
		}
	default: // focusRecent
		m.pickerFocus = focusFilter
		m.filter.Focus()
	}
	return m
}

// selectedWorktreePath is the path of the highlighted worktree row, or "" when
// the trailing "+ Create new worktree…" row is selected (no worktree).
func (m Model) selectedWorktreePath() string {
	if m.dashSel < 0 || m.dashSel >= len(m.dashRows) {
		return ""
	}
	return m.dashRows[m.dashSel].path
}

// ensureDetails kicks an async load of the highlighted worktree's three detail
// panels when its data isn't cached yet. A cache hit (entry already present, any
// state) or the "+ create" row returns no Cmd. The new entry's zero-value
// loadStates are loadPending, so the view shows spinners until the msgs land.
func (m Model) ensureDetails() (Model, tea.Cmd) {
	path := m.selectedWorktreePath()
	if path == "" {
		return m, nil
	}
	if m.details == nil {
		m.details = map[string]*worktreeDetails{}
	}
	if _, ok := m.details[path]; ok {
		return m, nil
	}
	m.details[path] = &worktreeDetails{}
	return m, tea.Batch(
		gitBranchesCmd(path),
		gitCommitsCmd(path),
		gitStatusCmd(path),
	)
}

// issueCountCmds fires loadIssueCountCmd for each row that has forge identifiers,
// when at least one of IssueCacheDir or FetchIssues is configured.
func (m Model) issueCountCmds(rows []repoRow) tea.Cmd {
	if m.cfg.IssueCacheDir == "" && m.cfg.FetchIssues == nil {
		return nil
	}
	var cmds []tea.Cmd
	for _, r := range rows {
		key, forgeName, owner, name, ok := rowForgeKey(r)
		if !ok {
			continue
		}
		cmds = append(cmds, loadIssueCountCmd(m.cfg, key, forgeName, owner, name))
	}
	return tea.Batch(cmds...)
}

// logKey appends a key diagnostic line to path (BRIDGE_NAV_DEBUG).
func logKey(path string, k tea.KeyMsg) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }() // best-effort close of a debug log file
	fmt.Fprintf(f, "string=%q type=%d runes=%q alt=%v\n", k.String(), int(k.Type), string(k.Runes), k.Alt)
}

// worktreeErrMessage maps a worktree.Resolve error to the modal's error line: a
// friendly, actionable message for the "target dir already exists" case, and the
// raw error string for everything else.
func worktreeErrMessage(err error) string {
	var wex *worktree.WorktreeExistsError
	if errors.As(err, &wex) {
		return fmt.Sprintf("worktree %q already exists — pick a different name, or remove .worktrees/%s", wex.Name, wex.Name)
	}
	return err.Error()
}
