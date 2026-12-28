package nav

import (
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/launcher"
	"github.com/freaxnx01/bridge/internal/overview"
)

type Model struct {
	cfg           Config
	width, height int
	spin          spinner.Model

	screen      screen
	pickerFocus focus
	showLegend  bool // ? toggles the status-glyph legend overlay (picker/dash only)

	filter       textinput.Model
	sessions     []sessionRow
	localRepos   []repoRow
	remoteRepos  []repoRow
	remoteState  loadState
	remoteAuth   string // a forge's rejection of its token, shown in the Repos title; "" when none
	pickerSel    int
	sessionSel   int
	forgeFilter  string          // active forge subfilter key ("" = All); session-local, ctrl+f cycles it
	archived     map[string]bool // refKey set of archived repos, from the remote cache
	showArchived bool            // ctrl+a reveals archived rows; session-local, default false
	mruPaths     []string        // raw MRU order (from recentMsg); resolved lazily by recentRepos
	recentSel    int
	// confirmClearRecent is the armed state of X ("clear the whole Recent
	// list"): the next key either confirms it (y) or cancels it. It needs its
	// own field rather than a prompt in m.status, because every key press
	// clears the status before the handlers run.
	confirmClearRecent bool

	repo        core.Repo
	dashRows    []dashRow
	dashSel     int
	dashFocus   dashFocus
	issues      []issueRow
	issueSel    int
	issuesState loadState
	notes       []noteFile
	ideasScroll int // top display-line offset of the Ideas pane
	todosScroll int // top display-line offset of the Todos pane
	notesState  loadState
	modal       *newWorktreeModal
	repoModal   *newRepoModal
	details     map[string]*worktreeDetails // per-worktree panel cache, keyed by path

	overview      overview.Snapshot
	overviewState loadState
	ovFocus       ovPane // which overview pane has focus
	ovRankedSel   int
	ovInboxSel    int

	agents            []agentRow
	agentsSel         int
	agentsState       loadState
	agentsUnavailable bool

	status     string
	statusKind statusKind
}

// statusKind is the severity of Model.status, so the footer can render a
// failure as a failure instead of in the same neutral style as progress.
// statusInfo is the zero value: a notice is only an error when a site says so.
type statusKind int

const (
	statusInfo statusKind = iota
	statusError
)

// setStatusError records text as a failure notice.
func (m *Model) setStatusError(text string) {
	m.status, m.statusKind = text, statusError
}

// setStatusInfo records text as a progress or information notice.
func (m *Model) setStatusInfo(text string) {
	m.status, m.statusKind = text, statusInfo
}

// clearStatus returns the footer to the settled state. It resets the severity
// as well as the text, so an error never carries over into the next notice.
func (m *Model) clearStatus() {
	m.status, m.statusKind = "ready", statusInfo
}

func initialModel(cfg Config) Model {
	if cfg.Backend == nil {
		cfg.Backend = launcher.NewBackend()
	}
	ti := textinput.New()
	ti.Placeholder = "filter…"
	ti.Prompt = "filter: "
	ti.Focus()
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	return Model{
		cfg:         cfg,
		spin:        sp,
		screen:      screenPicker,
		pickerFocus: focusFilter,
		filter:      ti,
		details:     map[string]*worktreeDetails{},
		remoteState: loadPending,
		status:      "ready",
	}
}

func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.spin.Tick,
		loadLocalReposCmd(m.cfg.ReposRoots),
		loadSessionsCmd(m.cfg.Backend, m.cfg.SlotsPath),
		loadRemoteCmd(m.cfg.RemoteCache),
	}
	if m.cfg.RecentPath != "" {
		cmds = append(cmds, loadRecentCmd(m.cfg.RecentPath))
	}
	return tea.Batch(cmds...)
}
