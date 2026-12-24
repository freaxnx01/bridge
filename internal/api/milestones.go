package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/milestone"
)

// ErrMilestonesUnsupported is returned when the repo's forge has no milestone
// client, the way ErrMergeUnsupported reports an unmergeable forge.
var ErrMilestonesUnsupported = errors.New("milestones are not supported for this forge")

// MilestoneRepo names a repo including its forge: the same owner/name can
// exist on both.
type MilestoneRepo struct {
	Forge string `json:"forge"`
	Repo  string `json:"repo"` // "owner/name"
}

// MilestoneCloseRequest asks for one milestone's open issues to be carried
// over and the milestone to be closed afterwards.
type MilestoneCloseRequest struct {
	MilestoneRepo
	Milestone int `json:"milestone"`
	Target    int `json:"target,omitempty"` // 0 = the backlog milestone
}

// MilestoneCloseResult is what a finished run did. Closed is always true: a
// run that did not reach the close answers with an error instead.
type MilestoneCloseResult struct {
	Moved  []int  `json:"moved"`
	Target string `json:"target"`
	Closed bool   `json:"closed"`
}

// MilestonesHandler serves the milestone area: the guarded read
// GET /api/milestones and the write POST /api/milestones/close. Each has its
// own handler so the mux can give them different guards.
type MilestonesHandler struct {
	List  func(ctx context.Context, repo MilestoneRepo) ([]forge.Milestone, error)
	Close func(ctx context.Context, req MilestoneCloseRequest) (milestone.Result, error)

	inflight sync.Map // MilestoneRepo -> struct{}: closes currently running
}

// ListHandler serves GET /api/milestones?forge=<forge>&repo=owner/name with
// every open milestone plus the closed ones the forge still counts open items
// in — those still hold issues to carry over.
func (h *MilestonesHandler) ListHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowGet(w, r) {
			return
		}
		ref := MilestoneRepo{Forge: r.URL.Query().Get("forge"), Repo: r.URL.Query().Get("repo")}
		if !validMilestoneRepo(w, ref) {
			return
		}
		milestones, err := h.List(r.Context(), ref)
		if err != nil {
			writeMilestoneError(w, "list milestones", ref, err)
			return
		}
		writeJSON(w, map[string][]forge.Milestone{"milestones": withLeftovers(milestones)})
	})
}

// CloseHandler serves POST /api/milestones/close. One close runs per repo at a
// time: a second click while the first is still moving issues would race it.
func (h *MilestonesHandler) CloseHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		req, ok := decodeMilestoneCloseRequest(w, r)
		if !ok {
			return
		}
		if _, running := h.inflight.LoadOrStore(req.MilestoneRepo, struct{}{}); running {
			writeError(w, http.StatusConflict, "a close is already running for this repo")
			return
		}
		defer h.inflight.Delete(req.MilestoneRepo)

		res, err := h.Close(r.Context(), req)
		if err != nil {
			writeMilestoneError(w, "close milestone", req.MilestoneRepo, err)
			return
		}
		slog.Info("milestone closed", "forge", req.Forge, "repo", req.Repo,
			"milestone", req.Milestone, "moved", len(res.Moved), "target", res.Target)
		moved := res.Moved
		if moved == nil {
			moved = []int{}
		}
		writeJSON(w, MilestoneCloseResult{Moved: moved, Target: res.Target, Closed: true})
	})
}

// withLeftovers keeps the milestones the area shows: the open ones, and the
// closed ones that still hold open items.
func withLeftovers(milestones []forge.Milestone) []forge.Milestone {
	out := make([]forge.Milestone, 0, len(milestones))
	for _, m := range milestones {
		if m.State == "open" || m.OpenIssues > 0 {
			out = append(out, m)
		}
	}
	return out
}

func validMilestoneRepo(w http.ResponseWriter, ref MilestoneRepo) bool {
	switch {
	case ref.Forge == "":
		writeError(w, http.StatusBadRequest, "forge is required")
	case !repoIsOwnerName(ref.Repo):
		writeError(w, http.StatusBadRequest, "repo must be owner/name")
	default:
		return true
	}
	return false
}

func decodeMilestoneCloseRequest(w http.ResponseWriter, r *http.Request) (MilestoneCloseRequest, bool) {
	var req MilestoneCloseRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLaunchBody)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return req, false
	}
	if !validMilestoneRepo(w, req.MilestoneRepo) {
		return req, false
	}
	switch {
	case req.Milestone <= 0:
		writeError(w, http.StatusBadRequest, "milestone must be positive")
	case req.Target < 0:
		writeError(w, http.StatusBadRequest, "target must not be negative")
	default:
		return req, true
	}
	return req, false
}

// writeMilestoneError maps a failure onto a status. The refusals the operator
// can act on carry their own wording; the forge's own message names repos and
// can carry a token, so it goes to the log only.
func writeMilestoneError(w http.ResponseWriter, what string, ref MilestoneRepo, err error) {
	var partial *milestone.PartialError
	switch {
	case errors.Is(err, ErrUnknownRepo):
		writeError(w, http.StatusNotFound, ErrUnknownRepo.Error())
	case errors.Is(err, milestone.ErrNotFound):
		writeError(w, http.StatusNotFound, milestone.ErrNotFound.Error())
	case errors.Is(err, milestone.ErrInvalidTarget):
		writeError(w, http.StatusConflict, milestone.ErrInvalidTarget.Error())
	case errors.Is(err, milestone.ErrNoTarget):
		writeError(w, http.StatusConflict, milestone.ErrNoTarget.Error())
	case errors.Is(err, ErrNoToken):
		writeError(w, http.StatusUnprocessableEntity, ErrNoToken.Error())
	case errors.Is(err, ErrMilestonesUnsupported):
		writeError(w, http.StatusUnprocessableEntity, ErrMilestonesUnsupported.Error())
	case errors.As(err, &partial):
		slog.Error(what+" stopped partway", "forge", ref.Forge, "repo", ref.Repo,
			"moved", len(partial.Moved), "issue", partial.Issue, "error", err)
		writeError(w, http.StatusBadGateway, partialMessage(partial))
	default:
		slog.Error(what+" failed", "forge", ref.Forge, "repo", ref.Repo, "error", err)
		writeError(w, http.StatusBadGateway, "forge call failed")
	}
}

// partialMessage says how far the run got, so the operator knows a retry picks
// up where it stopped rather than redoing the moves.
func partialMessage(partial *milestone.PartialError) string {
	moved := "moved " + movedIssues(len(partial.Moved))
	if partial.Issue != 0 {
		return fmt.Sprintf("%s, then #%d failed; the milestone was not closed. Run it again to continue.", moved, partial.Issue)
	}
	return moved + ", but the milestone could not be closed. Run it again to continue."
}

func movedIssues(n int) string {
	if n == 1 {
		return "1 issue"
	}
	return fmt.Sprintf("%d issues", n)
}
