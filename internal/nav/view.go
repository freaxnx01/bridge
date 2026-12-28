package nav

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var (
	colAccent = lipgloss.Color("#7aa2f7")
	colMuted  = lipgloss.Color("#6b7280")
	colText   = lipgloss.Color("#c0caf5")
	colOk     = lipgloss.Color("#9ece6a")
	colWarn   = lipgloss.Color("#e0af68")
	colBad    = lipgloss.Color("#f7768e")
	colBorder = lipgloss.Color("#3b3b58")
	colSelBg  = lipgloss.Color("#2a2b3d")

	stTitle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#bb9af7")).Bold(true)
	stMuted  = lipgloss.NewStyle().Foreground(colMuted)
	stText   = lipgloss.NewStyle().Foreground(colText)
	stAccent = lipgloss.NewStyle().Foreground(colAccent).Bold(true)
	stSel    = lipgloss.NewStyle().Background(colSelBg).Foreground(colText)
	stOk     = lipgloss.NewStyle().Foreground(colOk)
	stWarn   = lipgloss.NewStyle().Foreground(colWarn)
	stBad    = lipgloss.NewStyle().Foreground(colBad)
)

// legendEntry is one row of the ? status-glyph legend: a glyph rendered in
// its real style, a short meaning, and the group it's shown under.
type legendEntry struct {
	glyph   string
	style   lipgloss.Style
	meaning string
	group   string
}

// sessionDot maps a session state to its styled glyph. It is the single place
// a state becomes a dot, shared by the picker's Active-sessions panel and the
// dashboard's worktree list. Every glyph it can return must have an entry in
// legendEntries below.
//
// tmux reports attached/detached; Herdr reports its agent lifecycle
// (working/idle/blocked/done/unknown). Both vocabularies land here.
func sessionDot(state string) string {
	switch state {
	case "attached", "working":
		return stOk.Render("●")
	case "blocked":
		return stWarn.Render("●")
	case "detached", "idle", "done":
		return stMuted.Render("○")
	default:
		return stMuted.Render("·")
	}
}

// legendEntries documents every status glyph the picker/dashboard render. It
// is the single source viewLegend renders from, and is guarded by
// TestLegend_CoversAuditedGlyphs: adding, removing, or changing an entry here
// without updating that test's expected set fails the build. When you add or
// change a rendered status glyph, update this table (and the primary
// render site's comment pointing back here).
var legendEntries = []legendEntry{
	{"●", stOk, "session attached (tmux) · agent working (Herdr)", "Session"},
	{"●", stWarn, "agent blocked — waiting on you (Herdr)", "Session"},
	{"○", stMuted, "session detached (tmux) · agent idle or done (Herdr)", "Session"},
	{"·", stMuted, "no session (dashboard row)", "Session"},

	{"●N", stBad, "N modified/changed files", "Git status"},
	{"↑N", stWarn, "N commits ahead of upstream", "Git status"},
	{"↓N", stAccent, "N commits behind upstream", "Git status"},
	{"✓ clean", stOk, "nothing modified/diverged", "Git status"},
	{"⤳ no upstream", stMuted, "branch has no upstream tracking ref", "Git status"},
	{"?", stMuted, "dirty-state load error", "Git status"},
	// The spinner is a live widget (spinner.Model), not a static st*-styled
	// glyph; "⠋" (its first bubbles/spinner.Dot frame) stands in for it here.
	{"⠋", stMuted, "dirty-state loading (spinner)", "Git status"},

	{"↓ ", stMuted, "remote-only repo (not cloned; clone on select)", "Rows & selection"},
	{"●N", stWarn, "open-issue count on a repo row", "Rows & selection"},
	{"▸ ", stAccent, "selected row (picker list/sessions, create row)", "Rows & selection"},
	// The create-row action text renders unstyled (view.go:235), so its
	// legend entry uses the zero-value style — the honest representation.
	{"+", lipgloss.NewStyle(), "dashboard action row: create a new worktree", "Rows & selection"},

	{"●N open", stWarn, "repo open-issue count", "Header"},
	{"✎ <names>", stAccent, "present note files, e.g. ✎ ideas.md · TODO.md", "Header"},
}

// legendGroups is the fixed display order of legend sections.
var legendGroups = []string{"Session", "Git status", "Rows & selection", "Header"}

// viewLegend renders the ? overlay: legendEntries grouped by category, each
// glyph in its real style, followed by a close hint. Replaces the whole
// screen while open (View()'s early return), mirroring the viewRepoModal
// idiom (view.go:71-73).
func (m Model) viewLegend() string {
	colWidth := legendColWidth()
	var b strings.Builder
	for gi, group := range legendGroups {
		if gi > 0 {
			b.WriteString("\n")
		}
		b.WriteString(stTitle.Render(group) + "\n")
		for _, e := range legendEntries {
			if e.group != group {
				continue
			}
			b.WriteString("  " + legendRow(e, colWidth) + "\n")
		}
	}
	b.WriteString("\n" + stMuted.Render("? / esc to close"))
	return panel(m.width, "Legend", strings.TrimRight(b.String(), "\n"))
}

// legendColWidth is the glyph column width for viewLegend, sized from the
// widest glyph's DISPLAY width (lipgloss.Width, i.e. the unstyled rune count)
// plus one so every row gets at least one trailing space before its meaning.
func legendColWidth() int {
	w := 0
	for _, e := range legendEntries {
		if gw := lipgloss.Width(e.glyph); gw > w {
			w = gw
		}
	}
	return w + 1
}

// legendRow renders one legend line: the glyph in its real style, padded to
// colWidth by its unstyled DISPLAY width (not the styled string's rune count —
// a styled glyph carries ANSI escapes that %-Ns would count as visible width,
// breaking alignment on a real colored TTY), followed by the meaning.
func legendRow(e legendEntry, colWidth int) string {
	pad := colWidth - lipgloss.Width(e.glyph)
	if pad < 1 {
		pad = 1
	}
	return e.style.Render(e.glyph) + strings.Repeat(" ", pad) + e.meaning
}

// dashTwoColMin is the minimum terminal width for the master-detail dashboard;
// below it the dashboard renders list-only (today's layout), unchanged.
const dashTwoColMin = 90

func panel(w int, title, body string) string {
	head := stTitle.Render(" " + title + " ")
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colBorder).
		Padding(0, 1).
		Width(w - 2).
		Render(head + "\n\n" + body)
}

// panelH is panel with an explicit total height (borders included) so a column
// can be stretched to match the other column for a clean two-column frame.
func panelH(w, h int, title, body string) string {
	head := stTitle.Render(" " + title + " ")
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colBorder).
		Padding(0, 1).
		Width(w - 2).
		Height(h - 2).
		Render(head + "\n\n" + body)
}

func (m Model) View() string {
	if m.width == 0 || m.height == 0 {
		return "initialising…"
	}
	if m.showLegend {
		return m.viewLegend()
	}
	if m.screen == screenPicker {
		return m.viewPicker()
	}
	if m.screen == screenOverview {
		return m.viewOverview()
	}
	if m.screen == screenAgents {
		return m.viewAgents()
	}
	return m.viewDash()
}

// recentBlock renders the "Recent" section (heading + rows) for the picker,
// highlighting recentSel when focused. Rows reuse the Repos-list label and
// repoIssueTag so formatting matches. Returns the block (with a trailing blank
// line) and its rendered height; ("", 0) when the section is hidden.
func (m Model) recentBlock() (string, int) {
	if !m.recentVisible() {
		return "", 0
	}
	rows := m.recentRepos()
	var b strings.Builder
	b.WriteString(stMuted.Render("Recent") + "\n")
	for i, r := range rows {
		tag := repoIssueTag(r) + m.repoArchivedTag(r)
		if m.pickerFocus == focusRecent && i == m.recentSel {
			b.WriteString(stSel.Render(stAccent.Render("▸ ")+r.label+tag) + "\n")
		} else {
			b.WriteString("  " + stText.Render(r.label) + tag + "\n")
		}
	}
	s := b.String()
	return s + "\n", lipgloss.Height(s)
}

// viewForgeBar renders the forge subfilter as a segmented indicator drawn under
// the filter box: "forge:  [All]  GitHub  GitLab" with the active segment
// bracketed and highlighted (stSel, matching the create-repo modal's selected
// style). Returns "" (renders nothing) when one forge or fewer is present, so
// single-forge environments see no change.
func (m Model) viewForgeBar() string {
	if !m.forgeSubfilterVisible() {
		return ""
	}
	segs := []string{m.forgeSeg("", "All")}
	for _, o := range m.presentForges() {
		segs = append(segs, m.forgeSeg(o.key, o.label))
	}
	return stMuted.Render("forge:") + "  " + strings.Join(segs, "  ")
}

// forgeSeg renders one forge subfilter segment: bracketed + highlighted (stSel)
// when it is the active scope, plain otherwise.
func (m Model) forgeSeg(key, label string) string {
	if m.forgeFilter == key {
		return stSel.Render("[" + label + "]")
	}
	return stText.Render(label)
}

func (m Model) viewPicker() string {
	if m.repoModal != nil {
		return m.viewRepoModal()
	}
	w := m.width
	var sections []string

	if len(m.sessions) > 0 {
		var b strings.Builder
		for i, s := range m.sessions {
			dot := sessionDot(s.state)
			line := fmt.Sprintf("%s %-24s %-16s %-8s %s",
				dot, trunc(s.repoLabel, 24), trunc(s.worktree, 16), s.agent, s.lastAccessed)
			if m.pickerFocus == focusSessions && i == m.sessionSel {
				line = stSel.Render(stAccent.Render("▸ ") + line)
			} else {
				line = "  " + line
			}
			b.WriteString(line + "\n")
		}
		sections = append(sections, panel(w, "Active sessions  "+stMuted.Render("(↑ / tab · ⏎ attach)"), strings.TrimRight(b.String(), "\n")))
	}

	title := "Repos"
	switch m.remoteState {
	case loadPending:
		title = "Repos   " + m.spin.View() + " loading remote…"
	case loadErr:
		title = "Repos   " + stWarn.Render("remote unavailable (cached rows shown)")
	case loadPartial:
		title = "Repos   " + stWarn.Render("some remotes unavailable (partial results shown)")
	}
	// A rejected token is the one remote failure the user can act on, so it
	// replaces the generic wording with the forge, the owner and the .envrc to
	// fix. Truncated to the panel width: the notice carries a path, and a
	// second title line would change the frame height.
	if m.remoteAuth != "" && (m.remoteState == loadErr || m.remoteState == loadPartial) {
		title = "Repos   " + stWarn.Render(trunc(m.remoteAuth, max(w-16, 10)))
	}
	var rb strings.Builder
	rb.WriteString(m.filter.View() + "\n")
	forgeH := 0
	if bar := m.viewForgeBar(); bar != "" {
		rb.WriteString(bar + "\n")
		forgeH = 1
	}
	rb.WriteString("\n")
	recent, recentH := m.recentBlock()
	rb.WriteString(recent)
	rows := m.visibleRepos()
	if len(rows) == 0 {
		rb.WriteString(stMuted.Render("no repos — remote rows appear once loaded"))
	} else {
		sel := m.pickerSel
		if sel >= len(rows) {
			sel = len(rows) - 1
		}
		if sel < 0 {
			sel = 0
		}
		used := 0
		if len(sections) > 0 { // Active sessions panel already added above
			used = lipgloss.Height(strings.Join(sections, "\n"))
		}
		// Budget: terminal height minus the sessions panel and this panel's
		// chrome (borders + title + filter + blanks) + hint + scroll markers.
		maxVisible := m.height - used - 9 - recentH - forgeH
		if maxVisible < 3 {
			maxVisible = 3
		}
		start, end := windowAround(len(rows), sel, maxVisible)
		if start > 0 {
			rb.WriteString(stMuted.Render(fmt.Sprintf("  ↑ %d more", start)) + "\n")
		}
		for i := start; i < end; i++ {
			tag := repoIssueTag(rows[i]) + m.repoArchivedTag(rows[i])
			if m.pickerFocus == focusList && i == sel {
				rb.WriteString(stSel.Render(stAccent.Render("▸ ")+rows[i].label+tag) + "\n")
			} else {
				rb.WriteString("  " + stText.Render(rows[i].label) + tag + "\n")
			}
		}
		if end < len(rows) {
			rb.WriteString(stMuted.Render(fmt.Sprintf("  ↓ %d more", len(rows)-end)) + "\n")
		}
	}
	sections = append(sections, panel(w, title, strings.TrimRight(rb.String(), "\n")))

	hint := "↑↓ move · g/G first/last · ⏎ open/attach · / filter · r/^r refresh · ctrl+n new · tab panes · ? legend"
	if m.forgeSubfilterVisible() {
		hint += " · ctrl+f forge"
	}
	if len(m.archived) > 0 {
		hint += " · ctrl+a archived"
	}
	if m.filter.Value() != "" {
		// Only advertised while there is something to clear. With an empty
		// filter those two keys quit (update.go:413-427), so the segment would
		// invite the user to end the session, and the footer has no room to
		// spare either: hintLine/footerLine and the maxVisible budget above all
		// bake in a single hint row, which 15 more columns of fixed text push
		// into a soft wrap on a narrow terminal.
		hint += " · esc/^c clear"
	}
	if m.pickerFocus == focusRecent && m.cfg.ForgetRecent != nil {
		// Recent focus only: the hint row has no spare columns (see the
		// esc/^c note above), and in any other focus x and X are just
		// characters typed into the filter.
		hint += " · x forget · X clear all"
	}
	hint += " · q quit"
	if m.confirmClearRecent {
		// The prompt replaces the hint outright: while it is up, every other
		// key cancels it rather than doing what the hint advertises.
		// It bypasses hintLine, where a late notice would hide the prompt
		// while y still answers it.
		prompt := stMuted.Render("clear all recent repos? y confirm · any other key cancels")
		sections = append(sections, m.footerLine(prompt))
		return strings.Join(sections, "\n")
	}
	sections = append(sections, m.hintLine(hint))
	return strings.Join(sections, "\n")
}

func (m Model) viewDash() string {
	w := m.width
	headerTitle := "bridge nav · " + m.repo.Name
	if n := m.repoIssueCount(); n > 0 {
		headerTitle += "  " + stWarn.Render(fmt.Sprintf("●%d open", n))
	}
	if len(m.notes) > 0 {
		headerTitle += "  " + stAccent.Render("✎ "+m.notesNames())
	}
	header := panel(w, headerTitle, stMuted.Render(m.repo.Path))
	hint := m.hintLine("↑↓ move · tab panes · ⏎ attach/launch · n new worktree · ? legend · esc back · q quit")

	var body string
	if w < dashTwoColMin {
		// Narrow layout has no detail column, so stack the three backlog panes
		// below the worktree list. They are always shown (with placeholders) so
		// the layout is stable and a missing TODO.md is visible.
		parts := []string{
			panel(w, "Sessions & Worktrees", m.dashListBody(false)),
			m.issuesPanel(w, 0),
			m.ideasPanel(w, 0),
			m.todosPanel(w, 0),
		}
		body = strings.Join(parts, "\n")
	} else {
		leftW := clampInt(w*5/12, 40, 64)
		rightW := w - leftW
		listBody := m.dashListBody(true)
		// Right column has two modes: the selected worktree's Details when the
		// worktree list is focused, otherwise the three stacked backlog panes.
		rightAt := func(h int) string {
			if m.dashFocus == dashFocusWorktrees {
				return m.detailColumn(rightW, h)
			}
			return m.backlogColumn(rightW, h)
		}
		// Height budget from terminal size + fixed chrome (header/hint), NOT from
		// either column's natural content height — detailColumn's natural height
		// depends on the *selected* worktree's branch/commit/status data, which
		// would otherwise make the frame resize every time the cursor moves.
		h := m.height - lipgloss.Height(header) - lipgloss.Height(hint)
		if h < 3 {
			h = 3
		}
		left := panelH(leftW, h, "Sessions & Worktrees", listBody)
		body = lipgloss.JoinHorizontal(lipgloss.Top, left, rightAt(h))
	}

	out := header + "\n" + body + "\n" + hint
	if m.modal != nil {
		out += "\n" + m.viewModal()
	}
	return out
}

// dashListBody renders the worktree rows + the "+ create" row. compact drops the
// branch/agent/last-accessed columns so the list fits the narrower left column
// of the two-column layout; the full form is today's single-column layout.
func (m Model) dashListBody(compact bool) string {
	var b strings.Builder
	for i, r := range m.dashRows {
		dot := sessionDot(r.state)
		agent := r.agent
		if agent == "" {
			agent = "—"
		}
		name := trunc(r.worktree, 18)
		if r.isBase {
			label := r.branch
			if label == "" {
				label = m.repo.Name
			}
			name = trunc("★ "+label, 18)
		}
		var line string
		if compact {
			line = fmt.Sprintf("%s %-18s %-7s %s", dot, name, trunc(agent, 7), m.dirtyView(r))
		} else {
			la := r.lastAccessed
			if !r.hasSession {
				la = "(no session)"
			}
			line = fmt.Sprintf("%s %-18s %-14s %-8s %-12s %s",
				dot, name, trunc(r.branch, 14), agent, la, m.dirtyView(r))
		}
		if i == m.dashSel && m.dashFocus == dashFocusWorktrees {
			line = stSel.Render(stAccent.Render("▸ ") + line)
		} else {
			line = "  " + line
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("\n")
	createLine := "  + Create new worktree…"
	if m.dashSel == len(m.dashRows) && m.dashFocus == dashFocusWorktrees {
		createLine = stSel.Render(stAccent.Render("▸ ") + "+ Create new worktree…")
	}
	b.WriteString(createLine)
	return strings.TrimRight(b.String(), "\n")
}

// dirtyView renders the per-worktree git indicator. Precedence: loading/error
// first, then no-upstream, then the modified/ahead/behind tokens (zeros
// omitted), then "✓ clean" when nothing diverges.
func (m Model) dirtyView(r dashRow) string {
	switch r.dirtyState {
	case loadPending:
		return m.spin.View()
	case loadErr:
		return stMuted.Render("?")
	}
	var tokens []string
	if r.dirty.modified > 0 {
		tokens = append(tokens, stBad.Render(fmt.Sprintf("●%d", r.dirty.modified)))
	}
	if r.dirty.noUpstream {
		// No upstream means ahead/behind are undefined; show the marker instead.
		tokens = append(tokens, stMuted.Render("⤳ no upstream"))
	} else {
		if r.dirty.ahead > 0 {
			tokens = append(tokens, stWarn.Render(fmt.Sprintf("↑%d", r.dirty.ahead)))
		}
		if r.dirty.behind > 0 {
			tokens = append(tokens, stAccent.Render(fmt.Sprintf("↓%d", r.dirty.behind)))
		}
	}
	if len(tokens) == 0 {
		return stOk.Render("✓ clean")
	}
	return strings.Join(tokens, " ")
}

func (m Model) viewRepoModal() string {
	mo := m.repoModal
	if mo.step == repoModalName {
		body := "name: " + mo.name + "_\n\n" + stMuted.Render("⏎ next · esc cancel")
		if mo.err != "" {
			body += "\n" + stBad.Render(mo.err)
		}
		return panel(m.width, "New repo", body)
	}
	var b strings.Builder
	for i, ch := range repoForgeChoices {
		if i == mo.sel {
			b.WriteString(stSel.Render(stAccent.Render("▸ ")+ch.label) + "\n")
		} else {
			b.WriteString("  " + stText.Render(ch.label) + "\n")
		}
	}
	if mo.creating {
		b.WriteString("\n" + stMuted.Render("⏳ creating…"))
	} else {
		b.WriteString("\n" + stMuted.Render("↑↓ pick · ⏎ create · esc back"))
	}
	if mo.err != "" {
		b.WriteString("\n" + stBad.Render(mo.err))
	}
	return panel(m.width, "New repo · "+mo.name, strings.TrimRight(b.String(), "\n"))
}

func (m Model) viewModal() string {
	body := "name: " + m.modal.name + "_\n\n" +
		stMuted.Render("→ creates worktree-"+m.modal.name+" then launches the default agent") + "\n" +
		stMuted.Render("⏎ create & launch    esc cancel")
	if m.modal.err != "" {
		body += "\n" + stBad.Render(m.modal.err)
	}
	return panel(m.width, "New worktree", body)
}

// trunc clips plain (unstyled) text to at most n display columns, ending in
// "…" when it cuts. It walks runes, so a multi-byte rune (an em dash in a
// commit subject, an accented letter) is never split and a wide rune never
// overruns n.
func trunc(s string, n int) string {
	if lipgloss.Width(s) <= n {
		return s
	}
	if n <= 1 {
		return "…"
	}
	var b strings.Builder
	used := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if used+rw > n-1 {
			break
		}
		b.WriteRune(r)
		used += rw
	}
	return b.String() + "…"
}

// detailPanelChrome is the rows a detail panel spends outside its body: the
// rounded border top and bottom, the title line, and the blank line under it.
const detailPanelChrome = 4

// detailColumn renders the three stacked detail panels for the highlighted
// worktree, or a hint when the "+ create" row is selected, in exactly minH
// rows. Row caps come from minH, not m.height: Branches and Recent commits get
// a third of the body rows each, and Git status gets whatever remains, so a
// worktree with a lot of data windows its panels instead of growing the frame
// (#364). Every line is clipped to the panel's inner width, so one item is
// always one row.
func (m Model) detailColumn(w, minH int) string {
	path := m.selectedWorktreePath()
	if path == "" {
		hint := stMuted.Render("select a worktree to see its branches, commits & status")
		return stretchPanel(w, minH, "Details", hint)
	}
	per := max(1, (minH-3*detailPanelChrome)/3)
	inner := w - 4 // rounded border + Padding(0, 1), as noteFileBody uses
	d := m.details[path]
	branches := panel(w, "Branches", m.branchesBody(d, per, inner))
	commits := panel(w, "Recent commits", m.commitsBody(d, per, inner))
	statusH := minH - lipgloss.Height(branches) - lipgloss.Height(commits)
	statusMax := max(1, statusH-detailPanelChrome)
	status := stretchPanel(w, statusH, "Git status", m.statusBody(d, statusMax, inner))
	return lipgloss.JoinVertical(lipgloss.Left, branches, commits, status)
}

// issuesPanel renders the open-issues pane (a single bordered panel) for the
// dashboard repo, windowed around the selection and stretched to at least minH.
// The selection highlight shows only when the issues pane holds focus.
func (m Model) issuesPanel(w, minH int) string {
	title := "Open issues"
	if m.dashFocus == dashFocusIssues {
		title += "  " + stMuted.Render("(⏎ start worktree)")
	}
	return stretchPanel(w, minH, title, m.issuesBody(w, minH))
}

func (m Model) issuesBody(w, minH int) string {
	switch m.issuesState {
	case loadPending:
		return m.spin.View() + " loading…"
	case loadErr:
		return stMuted.Render("unavailable")
	}
	if len(m.issues) == 0 {
		return stOk.Render("✓ no open issues")
	}
	// Reserve panel chrome (border + title + blank lines + overflow markers) when
	// budgeting visible rows; fall back to a small window at natural height.
	maxVisible := minH - 6
	if maxVisible < 3 {
		maxVisible = 3
	}
	start, end := windowAround(len(m.issues), m.issueSel, maxVisible)
	var b strings.Builder
	if start > 0 {
		b.WriteString(stMuted.Render(fmt.Sprintf("  ↑ %d more", start)) + "\n")
	}
	for i := start; i < end; i++ {
		ir := m.issues[i]
		text := trunc(fmt.Sprintf("#%d %s", ir.number, ir.title), w-6)
		if m.dashFocus == dashFocusIssues && i == m.issueSel {
			b.WriteString(stSel.Render(stAccent.Render("▸ ")+text) + "\n")
		} else {
			b.WriteString("  " + stText.Render(text) + "\n")
		}
	}
	if end < len(m.issues) {
		b.WriteString(stMuted.Render(fmt.Sprintf("  ↓ %d more", len(m.issues)-end)) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// notesNames joins the present note file names for the header chip (e.g.
// "ideas.md · TODO.md").
func (m Model) notesNames() string {
	names := make([]string, 0, len(m.notes))
	for _, nf := range m.notes {
		names = append(names, nf.name)
	}
	return strings.Join(names, " · ")
}

// backlogColumn stacks the three backlog panes (Open Issues, Ideas, Todos) as
// the dashboard's right column when a backlog pane is focused. Each pane gets
// roughly a third of the height; the last absorbs the slack so the column
// bottom-aligns with the worktree list. minH <= 0 renders at natural height.
func (m Model) backlogColumn(w, minH int) string {
	per := (m.height - 14) / 3
	if per < 3 {
		per = 3
	}
	issues := m.issuesPanel(w, per)
	ideas := m.ideasPanel(w, per)
	todosH := minH - lipgloss.Height(issues) - lipgloss.Height(ideas)
	todos := m.todosPanel(w, todosH)
	return lipgloss.JoinVertical(lipgloss.Left, issues, ideas, todos)
}

// ideasPanel renders the repo-root ideas.md pane (a single bordered panel),
// scrolled by ideasScroll and stretched to at least minH.
func (m Model) ideasPanel(w, minH int) string {
	return m.noteFilePanel(w, minH, dashFocusIdeas, "Ideas", ideasFileName, m.ideaNote(), m.ideasScroll)
}

// todosPanel renders the repo-root TODO.md pane (a single bordered panel),
// scrolled by todosScroll and stretched to at least minH.
func (m Model) todosPanel(w, minH int) string {
	return m.noteFilePanel(w, minH, dashFocusTodos, "Todos", todoFileName, m.todoNote(), m.todosScroll)
}

// noteFilePanel renders one backlog note file as a bordered, scrollable panel.
// The title carries the on-disk file name when present, a (truncated) marker for
// a file clipped at notesMaxBytes, and a scroll hint when focused. wantName names
// the file for the "no <name>" placeholder when absent.
func (m Model) noteFilePanel(w, minH int, focus dashFocus, label, wantName string, nf *noteFile, scroll int) string {
	title := label
	if nf != nil {
		title += "  " + stMuted.Render("· "+nf.name)
		if nf.truncated {
			title += "  " + stMuted.Render("(truncated)")
		}
	}
	if m.dashFocus == focus {
		title += "  " + stMuted.Render("(↑↓ scroll)")
	}
	return stretchPanel(w, minH, title, m.noteFileBody(w, minH, wantName, nf, scroll))
}

// noteFileBody renders a single note file's windowed text. It shares the
// loading/error states with the other backlog notes (one notesState load), then
// shows a placeholder when the file is absent, the binary marker, or the
// scrolled text window with overflow markers.
func (m Model) noteFileBody(w, minH int, wantName string, nf *noteFile, scroll int) string {
	if text, ok := m.panelState(m.notesState); !ok {
		return text
	}
	if nf == nil {
		return stMuted.Render("no " + wantName)
	}
	if nf.binary {
		return stMuted.Render("(binary or non-text content)")
	}
	if len(nf.lines) == 0 {
		return stMuted.Render("(empty)")
	}
	// Reserve panel chrome (border + title + blank lines + overflow markers) when
	// budgeting visible rows; fall back to a small window at natural height.
	maxVisible := minH - 6
	if maxVisible < 3 {
		maxVisible = 3
	}
	start := clampInt(scroll, 0, max(0, len(nf.lines)-maxVisible))
	end := min(len(nf.lines), start+maxVisible)
	var b strings.Builder
	if start > 0 {
		b.WriteString(stMuted.Render(fmt.Sprintf("  ↑ %d more", start)) + "\n")
	}
	for i := start; i < end; i++ {
		b.WriteString(stText.Render(trunc(nf.lines[i], w-4)) + "\n")
	}
	if end < len(nf.lines) {
		b.WriteString(stMuted.Render(fmt.Sprintf("  ↓ %d more", len(nf.lines)-end)) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// stretchPanel renders a panel at least minH tall, falling back to its natural
// height when minH is smaller (or non-positive).
func stretchPanel(w, minH int, title, body string) string {
	nat := panel(w, title, body)
	if minH <= lipgloss.Height(nat) {
		return nat
	}
	return panelH(w, minH, title, body)
}

// panelState renders the spinner/unavailable text shared by the three panels
// while their data is loading or after an error; ok == true means render rows.
func (m Model) panelState(state loadState) (text string, ok bool) {
	switch state {
	case loadPending:
		return m.spin.View() + " loading…", false
	case loadErr:
		return stMuted.Render("unavailable"), false
	default:
		return "", true
	}
}

func (m Model) branchesBody(d *worktreeDetails, max, inner int) string {
	if d == nil {
		return m.spin.View() + " loading…"
	}
	if text, ok := m.panelState(d.branchesState); !ok {
		return text
	}
	if len(d.branches) == 0 {
		return stMuted.Render("(only this worktree)")
	}
	var b strings.Builder
	shown, more := windowList(len(d.branches), max)
	for i := 0; i < shown; i++ {
		br := d.branches[i]
		name := trunc(br.name, inner-2) // 2 = the "* " / "+ " / "  " marker
		switch {
		case br.current:
			b.WriteString(stAccent.Render("* " + name))
		case br.inWorktree:
			b.WriteString(stOk.Render("+ " + name))
		default:
			b.WriteString(stText.Render("  " + name))
		}
		b.WriteString("\n")
	}
	if more > 0 {
		b.WriteString(stMuted.Render(fmt.Sprintf("  … +%d more", more)))
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m Model) commitsBody(d *worktreeDetails, max, inner int) string {
	if d == nil {
		return m.spin.View() + " loading…"
	}
	if text, ok := m.panelState(d.commitsState); !ok {
		return text
	}
	if len(d.commits) == 0 {
		return stMuted.Render("(no commits)")
	}
	var b strings.Builder
	shown, more := windowList(len(d.commits), max)
	for i := 0; i < shown; i++ {
		c := d.commits[i]
		subject := trunc(c.subject, inner-lipgloss.Width(c.sha)-1)
		b.WriteString(stWarn.Render(c.sha) + " " + stText.Render(subject) + "\n")
	}
	if more > 0 {
		b.WriteString(stMuted.Render(fmt.Sprintf("… +%d more", more)))
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m Model) statusBody(d *worktreeDetails, max, inner int) string {
	if d == nil {
		return m.spin.View() + " loading…"
	}
	if text, ok := m.panelState(d.statusState); !ok {
		return text
	}
	if len(d.status) == 0 {
		return stOk.Render("✓ clean")
	}
	var b strings.Builder
	shown, more := windowList(len(d.status), max)
	for i := 0; i < shown; i++ {
		f := d.status[i]
		path := trunc(f.path, inner-lipgloss.Width(f.code)-1)
		b.WriteString(stBad.Render(f.code) + " " + stText.Render(path) + "\n")
	}
	if more > 0 {
		b.WriteString(stMuted.Render(fmt.Sprintf("… +%d more", more)))
	}
	return strings.TrimRight(b.String(), "\n")
}

// windowList returns how many of n items to show given max rows, reserving one
// row for a "… +N more" line when there is overflow. more is the hidden count.
func windowList(n, max int) (shown, more int) {
	if max < 1 {
		max = 1
	}
	if n <= max {
		return n, 0
	}
	shown = max - 1
	if shown < 1 {
		shown = 1
	}
	return shown, n - shown
}

// repoIssueCount returns the loaded open-issue count for the current dashboard repo.
func (m Model) repoIssueCount() int {
	key := m.repo.Forge + "/" + m.repo.Owner + "/" + m.repo.Name
	for _, r := range m.localRepos {
		if k, _, _, _, ok := rowForgeKey(r); ok && k == key {
			return r.issueCount
		}
	}
	return 0
}

// repoIssueTag returns a short styled issue-count suffix for a picker row, or ""
// when the count is zero or not yet loaded.
func repoIssueTag(r repoRow) string {
	if r.issueState != loadOK || r.issueCount <= 0 {
		return ""
	}
	return "  " + stWarn.Render(fmt.Sprintf("●%d", r.issueCount))
}

// repoArchivedTag marks a row the archived filter would normally hide, so a
// revealed row never looks like an ordinary one. Empty unless revealed.
func (m Model) repoArchivedTag(r repoRow) string {
	if !m.showArchived || !m.archived[repoRowKey(r)] {
		return ""
	}
	return "  " + stMuted.Render("archived")
}

// hintLine renders the bottom line of a screen: the status notice when there is
// one, otherwise the muted key hints. Model.status is where every nav outcome
// already routes — backend launch/attach failures (execDoneMsg), clone and
// worktree-create failures, agent resolution, and the overview's "⏎ show
// link/path" — so a screen that never draws it reports nothing at all, and a
// keypress whose effect is invisible looks like a dead key.
//
// The notice replaces the hint text instead of adding a line, so the frame
// height does not depend on whether there is something to say (issues
// #256/#258: the dashboard grid must not bounce). A failure renders in stBad
// and progress in stText, so an error reads as one (#287).
func (m Model) hintLine(left string) string {
	if notice := m.statusNotice(); notice != "" {
		return m.footerLine(m.statusStyle().Render(notice))
	}
	return m.footerLine(stMuted.Render(left))
}

// statusStyle is the style the current notice renders in: the error colour for
// a failure, the normal text colour for progress. Colour is the whole
// distinction — there is no prefix glyph and no change to the text itself.
func (m Model) statusStyle() lipgloss.Style {
	if m.statusKind == statusError {
		return stBad
	}
	return stText
}

// statusNotice is the status worth showing the user, clamped to exactly one
// line that fits the terminal, or "" when there is nothing to report.
//
// "ready" is the settled state, not a notice — it is what entering a dashboard
// and every successful run plan set, so rendering it would permanently displace
// the hints with a word that carries no information.
//
// The clamping is not cosmetic. Unlike the fixed hint text it replaces,
// Model.status is arbitrary — a herdr server message, an err.Error(), a clone
// path — and a worktree gitError carries git's whole CombinedOutput, so
// "worktree create failed: …" spans several lines. Both screens budget the
// footer as one line (viewDash subtracts lipgloss.Height(hint) from the panel
// height; the picker's own budget bakes in a single hint row), so extra lines
// shrink the panels or push the frame past the terminal, and an over-wide line
// soft-wraps into the same overflow. Either way the grid moves — the bounce
// #256/#258 exist to prevent.
func (m Model) statusNotice() string {
	if m.status == "ready" {
		return ""
	}
	notice := m.status
	if i := strings.IndexByte(notice, '\n'); i >= 0 {
		notice = strings.TrimRight(notice[:i], "\r")
	}
	if room := m.noticeWidth(); room > 0 {
		notice = trunc(notice, room)
	}
	return notice
}

// noticeWidth is how much width the footer's left segment may occupy: the
// terminal minus the version pinned right and the single space before it.
// Returns 0 when the width is not known yet, which leaves the notice unclamped
// rather than truncating against a bogus budget.
func (m Model) noticeWidth() int {
	if m.width <= 0 {
		return 0
	}
	if m.cfg.Version == "" {
		return m.width
	}
	return m.width - lipgloss.Width(m.cfg.Version) - 1
}

// footerLine lays out an already-styled left segment with the version pinned to
// the bottom-right of the terminal width.
func (m Model) footerLine(left string) string {
	if m.cfg.Version == "" || m.width <= 0 {
		return left
	}
	r := stMuted.Render(m.cfg.Version)
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(r)
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + r
}
