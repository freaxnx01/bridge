// cmd/bridge/serve.go
package main

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/freaxnx01/bridge/internal/agentview"
	"github.com/freaxnx01/bridge/internal/api"
	"github.com/freaxnx01/bridge/internal/capture"
	"github.com/freaxnx01/bridge/internal/cockpit"
	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/dispatch"
	"github.com/freaxnx01/bridge/internal/forge"
	imcp "github.com/freaxnx01/bridge/internal/mcp"
	"github.com/freaxnx01/bridge/internal/remote"
	"github.com/freaxnx01/bridge/internal/scope"
	"github.com/freaxnx01/bridge/internal/usage"
	"github.com/freaxnx01/bridge/internal/web"
)

var servePort int
var serveHost string
var serveAllowWrites bool

func init() {
	rootCmd.AddCommand(newServeCmd())
}

func newServeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start the Bridge WebUI HTTP server",
		RunE:  runServe,
	}
	cmd.Flags().IntVar(&servePort, "port", 7777, "port to listen on")
	cmd.Flags().StringVar(&serveHost, "host", "127.0.0.1", "host to bind to")
	cmd.Flags().BoolVar(&serveAllowWrites, "allow-writes", false,
		"expose write tools (put_file) over /api/tools/; off by default")
	return cmd
}

// restDeps derives the Deps for the REST tool surface. `bridge serve` had no
// write surface before /api/tools/ existed, so writes stay off unless the
// operator opts in with --allow-writes. An explicit read-only setting
// (--read-only on mcp serve, or BRIDGE_MCP_READONLY=1) always wins.
//
// The default matters more than it looks: requireBearer disables auth entirely
// when BRIDGE_API_TOKEN is unset, so a writable default would mean an
// unauthenticated file-write endpoint on the WebUI port.
func restDeps(base imcp.Deps, allowWrites bool) imcp.Deps {
	if !allowWrites {
		base.ReadOnly = true
	}
	return base
}

// requireBearer gates a handler behind a static bearer token. When token is
// empty, auth is disabled and next is returned unchanged (dev/LAN default). When
// set, requests must carry "Authorization: Bearer <token>" (constant-time
// compared) or receive 401.
func requireBearer(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get("Authorization"))
		if len(got) != len(want) || subtle.ConstantTimeCompare(got, want) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// originAllowlist is the set of Origin hosts (host[:port]) allowed to call the
// state-changing endpoints. It is an explicit allowlist, never derived from the
// request's own Host header: a DNS-rebinding page makes Origin and Host equal.
type originAllowlist map[string]bool

// newOriginAllowlist allows localhost and 127.0.0.1 on the serve port plus every
// entry of extra (comma-separated host[:port]; a scheme prefix is ignored).
func newOriginAllowlist(port int, extra string) originAllowlist {
	al := originAllowlist{
		fmt.Sprintf("localhost:%d", port): true,
		fmt.Sprintf("127.0.0.1:%d", port): true,
	}
	for _, e := range strings.Split(extra, ",") {
		e = strings.TrimSpace(e)
		if _, rest, ok := strings.Cut(e, "://"); ok {
			e = rest
		}
		if e = strings.ToLower(strings.TrimSuffix(e, "/")); e != "" {
			al[e] = true
		}
	}
	return al
}

// requireSameOrigin rejects state-changing browser requests whose Origin header
// is missing or not in the allowlist. It is the CSRF half of the write guard;
// the bearer token is the other.
func requireSameOrigin(allowed originAllowlist, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, err := url.Parse(r.Header.Get("Origin"))
		if err != nil || u.Host == "" || !allowed[strings.ToLower(u.Host)] {
			http.Error(w, "forbidden: origin not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireAllowedOriginIfPresent is requireSameOrigin for guarded reads: a
// browser sends no Origin on a same-origin GET, so a missing header passes, but
// an Origin that is present must be on the allowlist.
func requireAllowedOriginIfPresent(allowed originAllowlist, next http.Handler) http.Handler {
	checked := requireSameOrigin(allowed, next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") == "" {
			next.ServeHTTP(w, r)
			return
		}
		checked.ServeHTTP(w, r)
	})
}

// registerOverviewRoute mounts GET /api/overview behind the guard the other
// data-returning routes use: token configured, bearer, allowed origin. The
// overview resolves per-owner forge tokens, so it can carry issue titles and
// URLs from private repos and must not be readable without the bearer.
func registerOverviewRoute(mux *http.ServeMux, h http.Handler, token string, origins originAllowlist) {
	mux.Handle("/api/overview", requireTokenConfigured(token,
		requireBearer(token, requireAllowedOriginIfPresent(origins, h))))
}

func runServe(cmd *cobra.Command, _ []string) error {
	hub := web.NewHub()
	ctx, cancel := context.WithCancel(cmd.Context())
	defer cancel()
	go hub.Run(ctx)

	notify := func(eventType string, data any) {
		hub.Broadcast(web.Event{Type: eventType, Data: data})
	}

	// Built once, up here: /api/overview and /api/tools/ share these Deps, so
	// the overview resolves forge clients with the same caching resolver the
	// tools use. See buildMCPDeps in mcp.go.
	toolDeps, err := buildMCPDeps()
	if err != nil {
		return err
	}

	overviewH := &api.OverviewHandler{Build: toolDeps.BuildOverview}

	// One reloader for the process: the collector, /api/repos and the
	// dispatcher area all read the same file, re-read per call so an edit
	// applies while serve runs.
	repoScope := &scope.Reloader{Path: repoScopePath(), Log: slog.Default()}

	reposH := &api.ReposHandler{
		// reposWithMeta, not discoverAllRoots: discovery alone leaves Desc and Topics
		// empty, because those live in the repo-meta.json cache rather than on disk in
		// the clone. GET /api/repos is what FlowHub's Skills:Bridge catalogue reads, and
		// its repo inference matches on name + description — served un-enriched, every
		// description is blank and inference silently degrades to name-only matching.
		//
		// Scoped: a repo this instance hides is absent from the list and its
		// detail answers 404, without the forge call the detail would cost.
		Discover: scopedRepos(reposWithMeta, repoScope.Current),
		Issues: func(c context.Context, forgeName, owner, repo string) ([]forge.Issue, error) {
			cl := clientFor(forgeName)
			if cl == nil {
				return nil, nil
			}
			return cl.ListOpenIssues(c, owner, repo)
		},
		Create: func(c context.Context, name, forgeName string, private bool) (core.Repo, error) {
			repo, _, err := createAndClone(c, name, forgeName, private)
			return repo, err
		},
		Notify: notify,
	}

	captureH := newCaptureHandler(reposWithMeta, notify)

	agentsH := &api.AgentsHandler{
		List: func(ctx context.Context) ([]agentview.Session, error) {
			return agentview.List(ctx, agentview.ExecRunner{})
		},
	}

	apiMux := http.NewServeMux()
	apiMux.Handle("/api/repos/", reposH)
	apiMux.Handle("/api/repos", reposH)
	apiToken := os.Getenv("BRIDGE_API_TOKEN")
	apiMux.Handle("/api/capture/", requireBearer(apiToken, captureH))
	// /api/tools/ shares the same Deps construction as bridge mcp serve so the
	// two transports cannot drift on PathAllowlist, ReadOnly, or the client
	// resolver. See buildMCPDeps in mcp.go and internal/mcp/rest.go.
	apiMux.Handle("/api/tools/", requireBearer(apiToken, imcp.RESTHandler(restDeps(toolDeps, serveAllowWrites))))
	apiMux.Handle("/api/agents", agentsH)

	clients := cachedClients(clientForMCP(reposRoots()))
	bots := pipelineBots(os.Getenv(envPipelineBots))
	collector := cockpit.NewCollector(cockpitSources(clients, bots, repoScope), cockpit.DefaultIntervals(), time.Now, func(ev string) {
		hub.Broadcast(web.Event{Type: ev})
	})
	go collector.Run(ctx)
	pipelineH := pipelineHandler(ctx, collector, reposWithMeta, clients)
	origins := newOriginAllowlist(servePort, os.Getenv("BRIDGE_COCKPIT_ORIGINS"))
	registerOverviewRoute(apiMux, overviewH, apiToken, origins)
	guarded := requireTokenConfigured(apiToken, requireBearer(apiToken, requireSameOrigin(origins, pipelineH)))
	inboxH := &api.InboxHandler{
		Inbox:  collector.Inbox,
		Detail: collector.IssueDetail,
		Merge: func(c context.Context, req api.MergeRequest) (api.MergeResult, error) {
			res, err := mergeInboxCard(c, collector, reposWithMeta, clients, bots, req)
			if err != nil {
				return res, err
			}
			// On the server ctx, like the launch path: the refresh must outlive
			// the request that triggered it, so the merged card leaves the inbox
			// without waiting for the 10-minute issues tick.
			owner, name, _ := strings.Cut(req.Repo, "/")
			go collector.CollectRepo(ctx, owner, name)
			return res, nil
		},
	}
	// One cache for the process: the diff is read lazily per click, and a card
	// reopened at the same head must not cost another forge call.
	diffCache := cockpit.NewDiffCache(diffCacheSize)
	diffH := &api.DiffHandler{
		Diff: func(c context.Context, owner, name string, number int) (cockpit.Diff, error) {
			return inboxDiff(c, collector, reposWithMeta, clients, diffCache, owner, name, number)
		},
	}
	registerInboxRoutes(apiMux, inboxH, diffH, apiToken, origins)
	// The dispatcher's own history: read-only and open, like GET /api/pipeline.
	// It reads the tick journal off disk — no forge call, no local state write.
	apiMux.Handle("/api/dispatch/", &api.DispatchHandler{
		Ticks: func(since time.Time) ([]dispatch.JournalRecord, error) {
			return dispatch.ReadJournal(dispatchJournalDir(), since)
		},
		// One read of the scope file per request, and that scope then judges
		// every decision in the response. The journal names an owner and a
		// repo but no forge, and the dispatcher only ever acts on GitHub.
		Scope: func() func(owner, name string) bool {
			s, _ := repoScope.Current()
			return func(owner, name string) bool { return s.Allows("github", owner, name) }
		},
	})
	registerUsageRoutes(apiMux, newUsageHandler())
	apiMux.Handle("/api/pipeline", pipelineH) // GET only; the handler answers other methods with 405
	apiMux.Handle("/api/pipeline/refresh", guarded)
	apiMux.Handle("/api/pipeline/enrich", guarded)
	apiMux.Handle("/api/pipeline/dispatch", guarded)
	apiMux.Handle("/api/pipeline/clear-lock", guarded)
	apiMux.Handle("/api/pipeline/clear-reenrich", guarded)

	// Broadcast overview-updated every 10s so connected clients stay live.
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				hub.Broadcast(web.Event{Type: "overview-updated"})
				hub.Broadcast(web.Event{Type: "agents-updated"})
			}
		}
	}()

	addr := fmt.Sprintf("%s:%d", serveHost, servePort)
	srv := &http.Server{
		Addr:    addr,
		Handler: web.NewServer(hub, apiMux).Handler(),
		// WriteTimeout is intentionally 0: SSE connections are long-lived streams
		// and a write deadline would terminate them prematurely.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	slog.Info("Bridge WebUI", "addr", "http://"+addr)

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-quit
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutCancel()
		srv.Shutdown(shutCtx) //nolint:errcheck // shutdown errors (e.g. context deadline exceeded) are not actionable at process exit
	}()

	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// newCaptureHandler wires POST /api/capture/idea and /api/capture/issue to
// repo discovery and the forge. discover is injected so the discovery failure
// path is testable without a filesystem.
//
// Both closures check the discovery error before resolving anything: with it
// discarded, an empty repo slice made `core.ResolveAlias` answer
// ErrAliasNotFound — a 404 "unknown alias" for an alias that may well exist —
// and the target path blamed the target instead. Wrapped, it falls through
// writeCaptureError's default branch to a 500 naming the real failure.
func newCaptureHandler(discover func() ([]core.Repo, error), notify func(eventType string, data any)) *api.CaptureHandler {
	return &api.CaptureHandler{
		Idea: func(c context.Context, p api.IdeaParams) (string, error) {
			repos, err := discover()
			if err != nil {
				return "", fmt.Errorf("discover repos: %w", err)
			}
			var tgt capture.Target
			if p.Alias != "" {
				r, err := core.ResolveAlias(p.Alias, repos)
				if err != nil {
					return "", err // ErrAliasNotFound / ErrAliasAmbiguous → mapped by the handler
				}
				tgt = capture.Target{Owner: r.Owner, Repo: r.Name}
			} else {
				resolved, err := resolveCaptureTarget(p.Target, os.Getenv("BRIDGE_IDEAS_LAB_REPO"), repos)
				if err != nil {
					return "", err
				}
				tgt = resolved
			}
			tok, ok := remote.GitHubToken(reposRoots(), tgt.Owner)
			if !ok {
				return "", fmt.Errorf("no github token for owner %q", tgt.Owner)
			}
			return capture.CaptureIdea(c, forge.NewGithubClient(tok, os.Getenv("BRIDGE_GITHUB_API")), tgt, p.Text, time.Now())
		},
		Issue: func(c context.Context, p api.IssueParams) (forge.Issue, error) {
			repos, err := discover()
			if err != nil {
				return forge.Issue{}, fmt.Errorf("discover repos: %w", err)
			}
			var owner, repo, forgeName string
			if p.Alias != "" {
				r, err := core.ResolveAlias(p.Alias, repos)
				if err != nil {
					return forge.Issue{}, err // ErrAliasNotFound / ErrAliasAmbiguous → mapped by the handler
				}
				owner, repo, forgeName = r.Owner, r.Name, r.Forge
			} else {
				tgt, err := resolveIssueTarget(p.Owner+"/"+p.Repo, repos)
				if err != nil {
					return forge.Issue{}, err
				}
				owner, repo, forgeName = tgt.Owner, tgt.Repo, tgt.Forge
			}
			creator, err := issueCreatorFor(forgeName, owner)
			if err != nil {
				return forge.Issue{}, err
			}
			return capture.CaptureIssue(c, creator, owner, repo, p.Title, p.Body)
		},
		Notify: notify,
	}
}

// diffCacheSize is how many pull-request diffs the cockpit keeps in memory.
// Patches are the largest thing it caches, and the operator works through a
// handful of cards at a time.
const diffCacheSize = 32

// registerInboxRoutes mounts the inbox: its reads are open, and its one write,
// the merge, is guarded like the pipeline actions.
func registerInboxRoutes(mux *http.ServeMux, h *api.InboxHandler, diffH *api.DiffHandler,
	token string, origins originAllowlist) {
	mux.Handle("/api/inbox", h) // read-only, open like GET /api/pipeline
	// The issue detail. Open too, but it is the only open endpoint that can
	// reach the forge, so the collector answers it from its comment cache
	// within detailTTL and only for issues the inbox already lists — a page
	// looping it cannot burn the token's REST quota or read anything else.
	mux.Handle("/api/inbox/", h)
	// The one write the inbox owns. Registered as its own exact pattern, which
	// wins over /api/inbox/ in ServeMux, and behind the same guard the pipeline
	// actions use: token configured, bearer, same origin.
	mux.Handle("/api/inbox/merge", requireTokenConfigured(token,
		requireBearer(token, requireSameOrigin(origins, h.MergeHandler()))))
	// The diff: the only inbox read that serves source code, so it is the
	// inbox's only token-guarded GET. No Origin check — a browser sends no Origin on a
	// same-origin GET, and a bearer header is never attached cross-site, so
	// the read is not CSRF-able.
	mux.Handle("/api/inbox/diff", requireTokenConfigured(token, requireBearer(token, diffH)))
}

// registerUsageRoutes mounts this host's weekly subscription usage: read-only
// and open, like the dispatcher's history.
//
// Open is a deliberate call, not the inbox's posture inherited by default. The
// response carries no source code and no secrets, but it does name this host,
// its projects (home-relative, absolute only for work outside $HOME), its
// worktrees and its session IDs. That is metadata about what the operator works
// on, so it is open on the same terms as the rest of the cockpit's reads: fine
// on the 127.0.0.1 default and on the trusted LAN `bridge-serve.service` binds
// to, and not something to expose to a network the operator does not own. An
// operator reaching the cockpit from a phone off-LAN should tunnel rather than
// bind it publicly — see docs/cockpit.md, "Auth".
func registerUsageRoutes(mux *http.ServeMux, h *api.UsageHandler) {
	// The scanner's per-file cache lives on the handler, so a reloaded Stats
	// page does not re-read the whole transcript tree.
	mux.Handle("/api/usage/weekly", h)
}

// newUsageHandler wires the weekly usage view to this host's transcripts, the
// dispatch ledger and the dispatch config. The scanner is built once per
// process so its per-file cache survives between page loads.
func newUsageHandler() *api.UsageHandler {
	scanner := &usage.Scanner{Root: transcriptRoot()}
	host, err := os.Hostname()
	if err != nil {
		// Only a label on a page that already says "this host only".
		host = "unknown"
		slog.Warn("hostname unavailable for the usage view", "error", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		slog.Warn("home directory unavailable for the usage view", "error", err)
	}
	return &api.UsageHandler{
		Host: host,
		Home: home,
		Sources: api.UsageSources{
			Entries: scanner.Scan,
			Runs: func() ([]usage.Run, error) {
				ledger, err := usage.LoadLedger(dispatchLedgerPath())
				return ledger.Runs, err
			},
			Config: loadDispatchConfig,
		},
	}
}
