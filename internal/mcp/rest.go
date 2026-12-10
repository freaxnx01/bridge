package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// RESTHandler serves the file toolset over plain HTTP at POST /api/tools/{name}.
//
// It lives in this package on purpose: the input structs and handler methods are
// unexported, and sharing them is what stops the REST and MCP surfaces drifting.
// There is one implementation of each tool; this is a second transport, not a
// second copy.
func RESTHandler(deps Deps) http.Handler {
	return &restHandler{deps: deps}
}

type restHandler struct{ deps Deps }

// maxToolBody bounds a tool request body. Generous enough for a put_file
// document, small enough that buffering one for the log line below cannot be
// turned into a memory cost by a caller sending an endless body.
const maxToolBody = 1 << 20

// ServeHTTP times the dispatch below and writes the one request log line. The
// MCP surface gets the same line from requestLogMiddleware.
func (h *restHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	tool := strings.TrimPrefix(r.URL.Path, "/api/tools/")

	// Buffer the body so forge/owner/repo can be read for the log line, then
	// hand the handler an identical copy. The body itself is never logged.
	var tgt target
	if r.Method == http.MethodPost && r.Body != nil {
		// The cap stays on r.Body when the read fails, so a body past it errors
		// again in restCall's decoder and lands as a 400 — the same answer the
		// streaming decoder used to give, with nothing past the cap buffered.
		r.Body = http.MaxBytesReader(w, r.Body, maxToolBody)
		if body, err := io.ReadAll(r.Body); err == nil {
			tgt = targetFromArgs(body)
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
	}

	rec := &statusRecorder{ResponseWriter: w}
	h.serve(rec, r)

	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	outcome := outcomeOK
	switch {
	case status < 400:
	case rec.invoked:
		// A tool ran and failed: its error text can echo caller input, so only
		// the status says what went wrong.
		outcome = outcomeToolError
	default:
		// Refused before any tool ran: wrong method, unknown tool, write tool on
		// a read-only server, undecodable body.
		outcome = outcomeTransportError
	}
	requestRecord{transport: "rest", method: r.Method, tool: tool, target: tgt,
		duration: time.Since(start), outcome: outcome, status: status}.log(r.Context())
}

func (h *restHandler) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		restError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	switch strings.TrimPrefix(r.URL.Path, "/api/tools/") {
	case "read_file":
		restCall(w, r, h.deps.handleReadFile)
	case "list_tree":
		restCall(w, r, h.deps.handleListTree)
	case "search_code":
		restCall(w, r, h.deps.handleSearchCode)
	case "put_file":
		// MCP enforces this by not registering the tool on a read-only server
		// (internal/mcp/server.go:82-93); REST has no registration step, so
		// the check is explicit here. The path allowlist, confirm=true draft
		// gate and sha-required-on-update check all live inside handlePutFile —
		// reimplementing any of them here is how the two transports drift.
		if h.deps.ReadOnly {
			restError(w, http.StatusForbidden, "write tools are disabled on this server")
			return
		}
		restCall(w, r, h.deps.handlePutFile)
	default:
		restError(w, http.StatusNotFound, "unknown tool")
	}
}

// restCall decodes In from the body, invokes the shared handler, and encodes Out.
// The *mcp.CallToolResult the handler returns is MCP presentation and is discarded.
func restCall[In any, Out any](
	w http.ResponseWriter,
	r *http.Request,
	handle func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, Out, error),
) {
	var in In
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		restError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	// The body decoded, so a failure from here on is the tool's, not the
	// transport's — which is what the log line's outcome turns on.
	if recorder, ok := w.(*statusRecorder); ok {
		recorder.invoked = true
	}

	_, out, err := handle(r.Context(), nil, in)
	if err != nil {
		// A caller's bad input is a 400, not a 500 — over MCP the two are
		// indistinguishable, but a REST client needs to tell them apart.
		if errors.Is(err, ErrInvalidInput) {
			restError(w, http.StatusBadRequest, err.Error())
			return
		}
		restError(w, http.StatusInternalServerError, err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func restError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
