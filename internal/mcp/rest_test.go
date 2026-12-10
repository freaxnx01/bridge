package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/freaxnx01/bridge/internal/forge"
)

// restRequest posts body to /api/tools/<tool> and returns the recorder.
func restRequest(t *testing.T, deps Deps, tool, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/tools/"+tool, strings.NewReader(body))
	w := httptest.NewRecorder()
	RESTHandler(deps).ServeHTTP(w, r)
	return w
}

func TestRESTHandler_UnknownTool(t *testing.T) {
	w := restRequest(t, Deps{}, "nope", `{}`)
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d (%s)", w.Code, w.Body.String())
	}
}

func TestRESTHandler_WrongMethod(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/tools/read_file", nil)
	w := httptest.NewRecorder()
	RESTHandler(Deps{}).ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("want 405, got %d", w.Code)
	}
}

func TestRESTHandler_MalformedBody(t *testing.T) {
	w := restRequest(t, Deps{}, "read_file", `{not json`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", w.Code)
	}
}

func TestRESTHandler_BodyPastCap_RejectedBeforeTheTool(t *testing.T) {
	gh := newFakeFull("github")
	gh.found = true
	body := `{"forge":"github","owner":"o","repo":"r","path":"` +
		strings.Repeat("p", maxToolBody) + `"}`

	w := restRequest(t, depsWith(map[string]*fakeFull{"github": gh}, nil), "read_file", body)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d (%s)", w.Code, w.Body.String())
	}
	// The cap refused it: the body never decoded, so the tool never ran.
	if !strings.Contains(w.Body.String(), "invalid JSON body") {
		t.Fatalf("want the undecodable-body error, got %s", w.Body.String())
	}
}

func TestRESTHandler_ReadFile_ReturnsHandlerOutput(t *testing.T) {
	gh := newFakeFull("github")
	gh.file = []byte("hello")
	gh.sha = "abc123"
	gh.found = true
	deps := depsWith(map[string]*fakeFull{"github": gh}, nil)

	w := restRequest(t, deps, "read_file",
		`{"forge":"github","owner":"o","repo":"r","path":"README.md"}`)

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d (%s)", w.Code, w.Body.String())
	}
	var out readFileOutput
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !out.Found || out.Content != "hello" || out.SHA != "abc123" {
		t.Fatalf("unexpected output: %+v", out)
	}
}

func TestRESTHandler_ListTree_ReturnsHandlerOutput(t *testing.T) {
	gh := newFakeFull("github")
	gh.entries = []forge.TreeEntry{{Path: "a.md", Type: "file"}}
	deps := depsWith(map[string]*fakeFull{"github": gh}, nil)

	w := restRequest(t, deps, "list_tree",
		`{"forge":"github","owner":"o","repo":"r","path":""}`)

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d (%s)", w.Code, w.Body.String())
	}
	var out listTreeOutput
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Entries) != 1 || out.Entries[0].Path != "a.md" {
		t.Fatalf("unexpected output: %+v", out)
	}
}

func TestRESTHandler_SearchCode_ForgejoTargetSurfacesWarning(t *testing.T) {
	// A Forgejo target has no code-search API — the MCP handler puts that in
	// warnings rather than returning a silent empty result. That behaviour
	// must survive the REST hop, otherwise a REST caller cannot tell "no
	// matches" from "we did not actually look."
	gh := newFakeFull("github")
	deps := depsWith(map[string]*fakeFull{"github": gh},
		[]Target{{Forge: "forgejo", Owner: "freax"}})

	w := restRequest(t, deps, "search_code",
		`{"query":"needle"}`)

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d (%s)", w.Code, w.Body.String())
	}
	var out searchCodeOutput
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Warnings) == 0 {
		t.Fatalf("want warnings surfaced, got %+v", out)
	}
}

func TestRESTHandler_ReadFile_HandlerErrorIs500(t *testing.T) {
	deps := depsWith(map[string]*fakeFull{}, nil) // no github client → handler errors

	w := restRequest(t, deps, "read_file",
		`{"forge":"github","owner":"o","repo":"r","path":"README.md"}`)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("want 500, got %d (%s)", w.Code, w.Body.String())
	}
}

func TestRESTHandler_PutFile_RefusedWhenReadOnly(t *testing.T) {
	gh := newFakeFull("github")
	deps := depsWith(map[string]*fakeFull{"github": gh}, nil)
	deps.ReadOnly = true

	w := restRequest(t, deps, "put_file",
		`{"forge":"github","owner":"o","repo":"r","path":"docs/x.md","content":"hi","message":"m","confirm":true}`)

	if w.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d (%s)", w.Code, w.Body.String())
	}
	if gh.putCalled {
		t.Fatalf("put_file must not have been called on a read-only server")
	}
}

func TestRESTHandler_PutFile_WithoutConfirmReturnsDraft(t *testing.T) {
	// The confirm gate lives inside handlePutFile — REST must not pre-empt it,
	// and a draft is a successful response, not an error.
	gh := newFakeFull("github")
	deps := depsWith(map[string]*fakeFull{"github": gh}, nil)

	w := restRequest(t, deps, "put_file",
		`{"forge":"github","owner":"o","repo":"r","path":"docs/x.md","content":"hi","message":"m"}`)

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d (%s)", w.Code, w.Body.String())
	}
	var out putFileOutput
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !out.Draft {
		t.Fatalf("want draft=true, got %+v", out)
	}
	if gh.putCalled {
		t.Fatalf("put_file must not have been called without confirm=true")
	}
}

func TestRESTHandler_PutFile_ConfirmedWriteSucceeds(t *testing.T) {
	// The happy path: confirm=true on a writable server actually writes and
	// returns a non-draft result. Previously only the two refusal branches were
	// covered, so nothing proved a REST caller could write at all.
	gh := newFakeFull("github")
	deps := depsWith(map[string]*fakeFull{"github": gh}, nil)

	w := restRequest(t, deps, "put_file",
		`{"forge":"github","owner":"o","repo":"r","path":"docs/x.md","content":"hi","message":"m","confirm":true}`)

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d (%s)", w.Code, w.Body.String())
	}
	var out putFileOutput
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Draft {
		t.Fatalf("want draft=false on a confirmed write, got %+v", out)
	}
	if !gh.putCalled {
		t.Fatalf("put_file should have been called on a confirmed write")
	}
}

func TestRESTHandler_InvalidInput_Is400NotServerError(t *testing.T) {
	// A REST caller must be able to tell its own mistake from a server failure.
	// search_code with no query is a client error, not a 500.
	deps := depsWith(map[string]*fakeFull{"github": newFakeFull("github")}, nil)

	w := restRequest(t, deps, "search_code", `{"query":""}`)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d (%s)", w.Code, w.Body.String())
	}
}
