package main

import (
	"log/slog"
	"os"
	"sync"

	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/remote"
)

// ownerTokenLookup resolves one owner's GitHub token from its direnv scope.
// It is the seam remote.GitHubToken sits behind, so the resolver can be driven
// in a test without direnv on PATH.
type ownerTokenLookup func(roots []string, owner string) (string, bool)

// ownerClient is one owner's dispatch client. A nil gh means no token resolved
// for that owner at all, which is a skip rather than an error: one unreachable
// account must not stop the other's repos from dispatching.
type ownerClient struct {
	gh *forge.GithubClient
	// newOwner says the token came from the owner's own .envrc and differs from
	// the one dispatch.env carries. It compares tokens, not accounts: a second
	// PAT of the same account counts too. Such an owner's repos are opt-in
	// (#498).
	newOwner bool
}

// dispatchClients resolves one GitHub client per owner for one tick. A tick is
// a fresh process, so the cache lives no longer than the tick that built it.
type dispatchClients struct {
	roots    []string
	envToken string
	apiBase  string
	lookup   ownerTokenLookup

	mu    sync.Mutex
	cache map[string]ownerClient
}

// newDispatchClients builds a resolver over roots, with envToken/apiBase as the
// fallback for an owner whose scope yields nothing.
func newDispatchClients(roots []string, envToken, apiBase string, lookup ownerTokenLookup) *dispatchClients {
	return &dispatchClients{
		roots: roots, envToken: envToken, apiBase: apiBase, lookup: lookup,
		cache: map[string]ownerClient{},
	}
}

// dispatchClientsFromEnv wires the production resolver: the owner's own .envrc
// first — the same lookup the MCP surface uses — then dispatch.env's GH_TOKEN.
func dispatchClientsFromEnv() *dispatchClients {
	return newDispatchClients(reposRoots(), os.Getenv("GH_TOKEN"),
		os.Getenv("BRIDGE_GITHUB_API"), remote.GitHubToken)
}

// forOwner returns the cached client for owner, resolving it on first use. A
// miss is cached too: a `direnv exec` per repo of a tokenless owner would cost
// one subprocess per repo for the same answer.
func (d *dispatchClients) forOwner(owner string) ownerClient {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c, ok := d.cache[owner]; ok {
		return c
	}
	c := d.resolve(owner)
	d.cache[owner] = c
	return c
}

// resolve builds one owner's client. The refresher re-runs the same lookup, so
// a PAT rotated mid-tick is picked up on the next 401 — and logs forge and
// owner only, never a token.
func (d *dispatchClients) resolve(owner string) ownerClient {
	if tok, ok := d.lookup(d.roots, owner); ok {
		gh := forge.NewGithubClient(tok, d.apiBase).
			WithTokenRefresh(func() (string, bool) {
				slog.Info("forge returned 401; re-resolving token", "forge", "github", "owner", owner)
				return d.lookup(d.roots, owner)
			})
		return ownerClient{gh: gh, newOwner: tok != d.envToken}
	}
	// The env token is the fallback, as before #498. A base with no token is
	// not access: the dispatch path writes labels, so a credential-less client
	// only turns every call into a 401. Skipping says so once per repo instead.
	if d.envToken == "" {
		return ownerClient{}
	}
	return ownerClient{gh: forge.NewGithubClient(d.envToken, d.apiBase)}
}
