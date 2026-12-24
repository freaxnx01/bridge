package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/freaxnx01/bridge/internal/api"
	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/milestone"
)

// milestoneCloseTimeout bounds one close run. It outlives the request, so an
// operator who closes the tab does not stop a run halfway through its moves.
const milestoneCloseTimeout = 2 * time.Minute

// milestoneClient resolves the forge client of the repo ref names. The forge
// is part of the lookup because the same owner/name can be cloned from both.
func milestoneClient(repos func() ([]core.Repo, error), resolve clientResolver, ref api.MilestoneRepo) (milestone.Client, core.Repo, error) {
	owner, name, _ := strings.Cut(ref.Repo, "/")
	all, err := repos()
	if err != nil {
		return nil, core.Repo{}, fmt.Errorf("list repos: %w", err)
	}
	i := slices.IndexFunc(all, func(r core.Repo) bool {
		return r.Forge == ref.Forge && r.Owner == owner && r.Name == name
	})
	if i < 0 {
		return nil, core.Repo{}, fmt.Errorf("%w: %s %s", api.ErrUnknownRepo, ref.Forge, ref.Repo)
	}
	r := all[i]
	if !boardForge(r.Forge) {
		return nil, r, fmt.Errorf("%w: %s", api.ErrMilestonesUnsupported, r.Forge)
	}
	client, err := repoClient(resolve, r)
	if errors.Is(err, errNoForgeClient) {
		return nil, r, fmt.Errorf("%w: %w", api.ErrNoToken, err)
	}
	if err != nil {
		return nil, r, err
	}
	m, ok := client.(milestone.Client)
	if !ok {
		return nil, r, fmt.Errorf("%w: %s", api.ErrMilestonesUnsupported, r.Forge)
	}
	return m, r, nil
}

// newMilestonesHandler wires both milestone endpoints to the real forges.
// refresh re-collects the repo after a close, so the board stops showing a
// milestone that is gone; it runs after a partial failure too, because the
// issues that did move are already elsewhere.
func newMilestonesHandler(repos func() ([]core.Repo, error), resolve clientResolver, refresh func(owner, name string)) *api.MilestonesHandler {
	return &api.MilestonesHandler{
		List: func(ctx context.Context, ref api.MilestoneRepo) ([]forge.Milestone, error) {
			client, r, err := milestoneClient(repos, resolve, ref)
			if err != nil {
				return nil, err
			}
			return client.ListMilestones(ctx, r.Owner, r.Name, "all")
		},
		Close: func(ctx context.Context, req api.MilestoneCloseRequest) (milestone.Result, error) {
			client, r, err := milestoneClient(repos, resolve, req.MilestoneRepo)
			if err != nil {
				return milestone.Result{}, err
			}
			// Detached from the request: a closed tab must not strand the
			// milestone halfway between its issues and its close.
			runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), milestoneCloseTimeout)
			defer cancel()
			res, err := milestone.Close(runCtx, client, milestone.Request{
				Owner: r.Owner, Repo: r.Name, Source: req.Milestone, Target: req.Target,
			})
			refresh(r.Owner, r.Name)
			return res, err
		},
	}
}

// registerMilestoneRoutes mounts the milestone area: the list is guarded like
// the other reads that resolve per-owner tokens, the close like the pipeline
// writes.
func registerMilestoneRoutes(mux *http.ServeMux, h *api.MilestonesHandler, token string, origins originAllowlist) {
	mux.Handle("/api/milestones", guardData(token, origins, h.ListHandler()))
	mux.Handle("/api/milestones/close", requireTokenConfigured(token,
		requireBearer(token, requireSameOrigin(origins, h.CloseHandler()))))
}
