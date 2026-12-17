# Serve mux bearer-wiring integration test — design

Issue: #245 · Status: approved (quick/headless enrich, 2026-12-17)

## Problem

`requireBearer` (`cmd/bridge/serve.go:72-85`) is unit-tested in isolation
(`cmd/bridge/serve_test.go:22-63`). Nothing asserts that `runServe` actually wraps
`/api/capture/` with it while leaving the read endpoints `/api/repos`,
`/api/overview` and `/api/agents` open. The registrations sit inline in `runServe`
(`cmd/bridge/serve.go:223-237`), which starts goroutines, reads env and binds a port.
A test therefore can't build that mux without running the server.

## Design

Extract the core API route registrations into a pure function, following the
existing `registerInboxRoutes` precedent (`cmd/bridge/serve.go:336-356`, tested by
`TestInboxRoutes_MergeGuarded_ReadsOpen` in `cmd/bridge/serve_test.go`):

```go
// coreRoutes are the raw (unguarded) handlers registerCoreAPIRoutes mounts.
type coreRoutes struct {
	Overview, Repos, Capture, Tools, Agents http.Handler
}

// registerCoreAPIRoutes mounts the overview, repos, capture, tools and agents
// endpoints. Reads stay open; capture and tools are bearer-gated here, not by the
// caller, so the auth boundary lives in one tested place.
func registerCoreAPIRoutes(mux *http.ServeMux, h coreRoutes, token string)
```

- The function **does the `requireBearer` wrapping itself**. If the caller passed
  pre-wrapped handlers, a test with fake handlers would prove nothing about the
  real wiring.
- `runServe` keeps building the handlers and keeps reading `BRIDGE_API_TOKEN`.
  It then calls `registerCoreAPIRoutes(apiMux, coreRoutes{…}, apiToken)` in place
  of the six inline `apiMux.Handle` lines. `buildMCPDeps()` and its error return
  stay in `runServe`. Only the unwrapped `imcp.RESTHandler(restDeps(...))` is
  passed as `Tools`.
- The pipeline, inbox and dispatch registrations are out of scope. They are
  already covered by `TestClearRoutes_GuardedLikeEnrich` and
  `TestInboxRoutes_MergeGuarded_ReadsOpen`.

## Test

`TestRegisterCoreAPIRoutes_CaptureGated_ReadsOpen` is a table-driven test through
the real function. Every handler is `okHandler()`, so a 200 means routing reached
the handler:

| token    | auth header       | path                   | want |
|----------|-------------------|------------------------|------|
| `secret` | none              | `/api/repos`           | 200  |
| `secret` | none              | `/api/repos/o/r`       | 200  |
| `secret` | none              | `/api/overview`        | 200  |
| `secret` | none              | `/api/agents`          | 200  |
| `secret` | none              | `/api/capture/issue`   | 401  |
| `secret` | none              | `/api/capture/idea`    | 401  |
| `secret` | none              | `/api/tools/read_file` | 401  |
| `secret` | `Bearer secret`   | `/api/capture/issue`   | 200  |
| `secret` | `Bearer secret`   | `/api/tools/read_file` | 200  |
| empty    | none              | `/api/capture/issue`   | 200  |

The last row pins the documented dev/LAN default: with no token, auth is off
(`cmd/bridge/serve.go:68-75`).

## Out of scope

- Behaviour changes to any handler or guard.
- The existing hand-built `toolsMux` helper test (`cmd/bridge/serve_test.go`). It
  stays as is.
- `docs/ideas.md`: the idea is already marked `status: filed (#245 …)`
  (`docs/ideas.md:24`).
