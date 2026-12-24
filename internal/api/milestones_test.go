package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/milestone"
)

func milestoneGet(t *testing.T, h *MilestonesHandler, query string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ListHandler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/milestones?"+query, nil))
	return w
}

func milestonePost(t *testing.T, h *MilestonesHandler, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.CloseHandler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/milestones/close", strings.NewReader(body)))
	return w
}

func TestMilestonesList_KeepsOpenAndStragglers(t *testing.T) {
	h := &MilestonesHandler{
		List: func(_ context.Context, repo MilestoneRepo) ([]forge.Milestone, error) {
			if repo != (MilestoneRepo{Forge: "github", Repo: "o/r"}) {
				t.Errorf("repo: %+v", repo)
			}
			return []forge.Milestone{
				{Number: 1, Title: "v1", State: "open"},
				{Number: 9, Title: "old", State: "closed", OpenIssues: 2},
				{Number: 8, Title: "done", State: "closed"},
			}, nil
		},
	}

	w := milestoneGet(t, h, "forge=github&repo=o%2Fr")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", w.Code, w.Body)
	}
	var got struct {
		Milestones []forge.Milestone `json:"milestones"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Milestones) != 2 || got.Milestones[0].Title != "v1" || got.Milestones[1].Title != "old" {
		t.Errorf("milestones: %+v, want v1 then old", got.Milestones)
	}
}

func TestMilestonesList_Empty_IsAnArray(t *testing.T) {
	h := &MilestonesHandler{
		List: func(context.Context, MilestoneRepo) ([]forge.Milestone, error) { return nil, nil },
	}

	w := milestoneGet(t, h, "forge=github&repo=o%2Fr")
	if body := strings.TrimSpace(w.Body.String()); body != `{"milestones":[]}` {
		t.Errorf("body = %s", body)
	}
}

func TestMilestonesClose_Success_ReportsMoved(t *testing.T) {
	var got MilestoneCloseRequest
	h := &MilestonesHandler{
		Close: func(_ context.Context, req MilestoneCloseRequest) (milestone.Result, error) {
			got = req
			return milestone.Result{Moved: []int{287, 321}, Target: "backlog"}, nil
		},
	}

	w := milestonePost(t, h, `{"forge":"forgejo","repo":"o/r","milestone":4,"target":6}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", w.Code, w.Body)
	}
	if got.Forge != "forgejo" || got.Repo != "o/r" || got.Milestone != 4 || got.Target != 6 {
		t.Errorf("request: %+v", got)
	}
	want := `{"moved":[287,321],"target":"backlog","closed":true}`
	if body := strings.TrimSpace(w.Body.String()); body != want {
		t.Errorf("body = %s, want %s", body, want)
	}
}

func TestMilestonesClose_NothingMoved_SerializesAnArray(t *testing.T) {
	h := &MilestonesHandler{
		Close: func(context.Context, MilestoneCloseRequest) (milestone.Result, error) {
			return milestone.Result{}, nil
		},
	}

	w := milestonePost(t, h, `{"forge":"github","repo":"o/r","milestone":4}`)
	want := `{"moved":[],"target":"","closed":true}`
	if body := strings.TrimSpace(w.Body.String()); body != want {
		t.Errorf("body = %s, want %s", body, want)
	}
}

func TestMilestones_BadInput_400(t *testing.T) {
	called := false
	h := &MilestonesHandler{
		List: func(context.Context, MilestoneRepo) ([]forge.Milestone, error) {
			called = true
			return nil, nil
		},
		Close: func(context.Context, MilestoneCloseRequest) (milestone.Result, error) {
			called = true
			return milestone.Result{}, nil
		},
	}
	gets := []struct{ name, query string }{
		{"missing forge", "repo=o%2Fr"},
		{"repo not owner/name", "forge=github&repo=x"},
	}
	for _, tc := range gets {
		t.Run("list "+tc.name, func(t *testing.T) {
			called = false
			if w := milestoneGet(t, h, tc.query); w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d (%s)", w.Code, w.Body)
			}
			if called {
				t.Fatal("List was called for a bad request")
			}
		})
	}
	posts := []struct{ name, body string }{
		{"invalid JSON", `{`},
		{"empty forge", `{"forge":"","repo":"o/r","milestone":1}`},
		{"repo not owner/name", `{"forge":"github","repo":"x","milestone":1}`},
		{"milestone not positive", `{"forge":"github","repo":"o/r","milestone":0}`},
		{"negative target", `{"forge":"github","repo":"o/r","milestone":1,"target":-1}`},
	}
	for _, tc := range posts {
		t.Run("close "+tc.name, func(t *testing.T) {
			called = false
			if w := milestonePost(t, h, tc.body); w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d (%s)", w.Code, w.Body)
			}
			if called {
				t.Fatal("Close was called for a bad request")
			}
		})
	}
}

func TestMilestones_WrongMethod_405(t *testing.T) {
	h := &MilestonesHandler{}
	cases := []struct {
		name, method, allow string
		handler             http.Handler
	}{
		{"post on the list", http.MethodPost, http.MethodGet, h.ListHandler()},
		{"get on the close", http.MethodGet, http.MethodPost, h.CloseHandler()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			tc.handler.ServeHTTP(w, httptest.NewRequest(tc.method, "/api/milestones", nil))
			if w.Code != http.StatusMethodNotAllowed {
				t.Fatalf("status = %d", w.Code)
			}
			if allow := w.Header().Get("Allow"); allow != tc.allow {
				t.Errorf("Allow = %q, want %q", allow, tc.allow)
			}
		})
	}
}

func TestMilestonesClose_AlreadyRunning_409(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	h := &MilestonesHandler{
		Close: func(_ context.Context, req MilestoneCloseRequest) (milestone.Result, error) {
			if req.Forge != "github" {
				return milestone.Result{}, nil
			}
			started <- struct{}{}
			<-release
			return milestone.Result{}, nil
		},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		first := httptest.NewRequest(http.MethodPost, "/api/milestones/close",
			strings.NewReader(`{"forge":"github","repo":"o/r","milestone":1}`))
		h.CloseHandler().ServeHTTP(httptest.NewRecorder(), first)
	}()
	t.Cleanup(func() {
		close(release)
		<-done
	})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the first close never started")
	}

	// The second request runs off the test goroutine: without the in-flight
	// guard it would block on release, and the test must fail, not hang.
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		h.CloseHandler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/milestones/close",
			strings.NewReader(`{"forge":"github","repo":"o/r","milestone":1}`)))
		second <- w
	}()
	var w *httptest.ResponseRecorder
	select {
	case w = <-second:
	case <-time.After(5 * time.Second):
		t.Fatal("second request blocked behind the first: the in-flight guard did not refuse it")
	}
	if w.Code != http.StatusConflict {
		t.Fatalf("second request: status = %d (%s)", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), "a close is already running for this repo") {
		t.Errorf("body = %s", w.Body)
	}

	other := milestonePost(t, h, `{"forge":"forgejo","repo":"o/r","milestone":1}`)
	if other.Code == http.StatusConflict {
		t.Errorf("the same owner/name on the other forge was blocked: %s", other.Body)
	}
}

func TestMilestonesClose_Errors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
		body string
	}{
		{"unknown repo", ErrUnknownRepo, http.StatusNotFound, "unknown repo"},
		{"milestone missing", milestone.ErrNotFound, http.StatusNotFound, "milestone not found"},
		{"invalid target", milestone.ErrInvalidTarget, http.StatusConflict, milestone.ErrInvalidTarget.Error()},
		{"no target", milestone.ErrNoTarget, http.StatusConflict, milestone.ErrNoTarget.Error()},
		{"no token", ErrNoToken, http.StatusUnprocessableEntity, ErrNoToken.Error()},
		{"unsupported forge", ErrMilestonesUnsupported, http.StatusUnprocessableEntity, ErrMilestonesUnsupported.Error()},
		{
			"move failed", &milestone.PartialError{Moved: []int{1, 2}, Issue: 7, Err: errors.New("secret detail")},
			http.StatusBadGateway, "moved 2 issues, then #7 failed; the milestone was not closed. Run it again to continue.",
		},
		{
			"close failed", &milestone.PartialError{Moved: []int{1, 2}, Err: errors.New("secret detail")},
			http.StatusBadGateway, "moved 2 issues, but the milestone could not be closed. Run it again to continue.",
		},
		{
			"one issue moved", &milestone.PartialError{Moved: []int{1}, Issue: 7, Err: errors.New("secret detail")},
			http.StatusBadGateway, "moved 1 issue, then #7 failed; the milestone was not closed. Run it again to continue.",
		},
		{"anything else", errors.New("secret detail"), http.StatusBadGateway, "forge call failed"},
	}
	for _, tc := range cases {
		t.Run("close "+tc.name, func(t *testing.T) {
			h := &MilestonesHandler{
				Close: func(context.Context, MilestoneCloseRequest) (milestone.Result, error) {
					return milestone.Result{}, fmt.Errorf("x: %w", tc.err)
				},
			}
			w := milestonePost(t, h, `{"forge":"github","repo":"o/r","milestone":1}`)
			assertErrorBody(t, w, tc.want, tc.body)
		})
		t.Run("list "+tc.name, func(t *testing.T) {
			h := &MilestonesHandler{
				List: func(context.Context, MilestoneRepo) ([]forge.Milestone, error) {
					return nil, fmt.Errorf("x: %w", tc.err)
				},
			}
			w := milestoneGet(t, h, "forge=github&repo=o%2Fr")
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d (%s)", w.Code, tc.want, w.Body)
			}
			if strings.Contains(w.Body.String(), "secret detail") {
				t.Errorf("the forge's own message leaked: %s", w.Body)
			}
		})
	}
}

func assertErrorBody(t *testing.T, w *httptest.ResponseRecorder, want int, message string) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status = %d, want %d (%s)", w.Code, want, w.Body)
	}
	var got errorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Error != message {
		t.Errorf("error = %q, want %q", got.Error, message)
	}
	if strings.Contains(w.Body.String(), "secret detail") {
		t.Errorf("the forge's own message leaked: %s", w.Body)
	}
}
