package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/control"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
)

// Air restarts leave previous holds protected for settlement. Limit each
// development slice to 5% of a small daily budget, never below one bid.
func grantSize(item domain.LineItem, risk domain.Micros, development bool) domain.Micros {
	const maximum = 30_000_000
	if !development || item.DailyBudgetMicros <= 0 {
		return maximum
	}
	return min(maximum, max(1, risk, domain.Micros(item.DailyBudgetMicros/20)))
}

type runtimeGrantState struct {
	requestID string
	grants    []lease.LeaseGrant
}

// superviseBudgetLeases acquires durable slices off the bid path.
func superviseBudgetLeases(ctx context.Context, configStore *control.SQLStore, budgets *lease.SQLBudgetStore, reserver *lease.ValkeyReserver, owner string, logger *slog.Logger, development bool) {
	supervisor := grantSupervisor{budgets, reserver, owner, logger, development}
	states := make(map[string]*runtimeGrantState)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		supervisor.refresh(ctx, configStore, states)
	}
}

type grantSupervisor struct {
	budgets     *lease.SQLBudgetStore
	reserver    *lease.ValkeyReserver
	owner       string
	logger      *slog.Logger
	development bool
}

func (g grantSupervisor) refresh(ctx context.Context, configStore *control.SQLStore, states map[string]*runtimeGrantState) {
	workCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	manifest, err := configStore.LoadPublishedManifest(workCtx)
	if err != nil {
		return
	}
	if _, err := g.budgets.ReclaimExpiredLeases(workCtx, time.Now().UTC()); err != nil {
		g.logger.Warn("runtime grant reclamation failed", slog.Any("error", err))
		return
	}
	for id, item := range manifest.LineItems {
		if !item.Active {
			continue
		}
		state := states[id]
		if state == nil {
			state = &runtimeGrantState{}
			states[id] = state
		}
		g.refreshItem(workCtx, state, id, item)
	}
}

func (g grantSupervisor) refreshItem(workCtx context.Context, state *runtimeGrantState, id string, item domain.LineItem) {
	now := time.Now().UTC()
	minRisk, riskErr := domain.CalculateSpendFromCPM(domain.Micros(item.BidCPMMicros), 1)
	if riskErr != nil {
		g.logger.DebugContext(workCtx, "invalid bid risk", "line_item", id, "error", riskErr)
	}
	if len(state.grants) == 2 && g.stillFunded(workCtx, state, now, minRisk) {
		return
	}
	var err error
	if state.requestID == "" {
		state.requestID, err = domain.NewUUIDv7()
		if err != nil {
			return
		}
	}
	allocate := g.budgets.AllocateRuntimeGrants
	if item.PaceDaily {
		allocate = g.budgets.AllocatePacedRuntimeGrants
	}
	grants, err := allocate(workCtx, id, g.owner, state.requestID, grantSize(item, minRisk, g.development), now)
	if item.PaceDaily && errors.Is(err, lease.ErrInsufficientBudget) {
		// A closed pacing window is normal. Keep serving any remaining lease.
		return
	}
	if err != nil {
		g.logger.Warn("runtime budget grant unavailable", slog.String("line_item", id), slog.Any("error", err))
		return
	}
	allow := make([]bool, len(grants))
	for i, grant := range grants {
		allow[i], err = g.budgets.ClaimRuntimeInstall(workCtx, grant.LeaseID)
		if err != nil {
			break
		}
	}
	if err != nil {
		return
	}
	if err := g.reserver.InstallRuntimeGrants(workCtx, grants, allow); err != nil {
		g.logger.Warn("runtime budget grant installation failed", slog.String("line_item", id), slog.Any("error", err))
		// Expired grants cannot be installed, and a lost-state grant
		// may not be refilled. Their SQL risk remains until grace.
		if !grants[0].ExpiresAt.After(now) {
			state.requestID = ""
		}
		return
	}
	state.grants = grants
	state.requestID = ""
}

func (g grantSupervisor) stillFunded(workCtx context.Context, state *runtimeGrantState, now time.Time, minRisk domain.Micros) bool {
	grants := state.grants
	today := now.Truncate(24 * time.Hour)
	healthy := grants[0].PeriodStart.Equal(today)
	enough := true
	for _, grant := range grants {
		available, readErr := g.reserver.AvailableForBid(workCtx, grant.ScopeID, now)
		healthy = healthy && readErr == nil && available >= max(1, minRisk)
		enough = enough && available > grant.Available/3
	}
	if healthy && grants[0].ExpiresAt.Sub(now) < 10*time.Second {
		renewed, renewErr := g.budgets.RenewRuntimeGrants(workCtx, grants, g.owner, now)
		if renewErr == nil {
			renewErr = g.reserver.RefreshRuntimeGrants(workCtx, renewed)
		}
		if renewErr != nil {
			healthy = false
			g.logger.Warn("runtime grant renewal failed", slog.Any("error", renewErr))
		} else {
			state.grants = renewed
		}
	}
	if !healthy {
		state.grants = nil
		return false
	}

	return enough && state.requestID == ""
}
