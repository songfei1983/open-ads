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
	states := make(map[string]*runtimeGrantState)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		func() {
			workCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			manifest, err := configStore.LoadPublishedManifest(workCtx)
			if err != nil {
				return
			}
			if _, err := budgets.ReclaimExpiredLeases(workCtx, time.Now().UTC()); err != nil {
				logger.Warn("runtime grant reclamation failed", slog.Any("error", err))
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
				now := time.Now().UTC()
				minRisk, _ := domain.CalculateSpendFromCPM(domain.Micros(item.BidCPMMicros), 1)
				if len(state.grants) == 2 {
					grants := state.grants
					today := now.Truncate(24 * time.Hour)
					healthy := grants[0].PeriodStart.Equal(today)
					enough := true
					for _, grant := range grants {
						available, readErr := reserver.AvailableForBid(workCtx, grant.ScopeID, now)
						healthy = healthy && readErr == nil && available >= max(1, minRisk)
						enough = enough && available > grant.Available/3
					}
					if healthy && grants[0].ExpiresAt.Sub(now) < 10*time.Second {
						renewed, renewErr := budgets.RenewRuntimeGrants(workCtx, grants, owner, now)
						if renewErr == nil {
							renewErr = reserver.RefreshRuntimeGrants(workCtx, renewed)
						}
						if renewErr != nil {
							healthy = false
							logger.Warn("runtime grant renewal failed", slog.Any("error", renewErr))
						} else {
							state.grants = renewed
						}
					}
					if !healthy {
						state.grants = nil
					} else if enough && state.requestID == "" {
						continue
					}
				}
				if state.requestID == "" {
					state.requestID, err = domain.NewUUIDv7()
					if err != nil {
						continue
					}
				}
				allocate := budgets.AllocateRuntimeGrants
				if item.PaceDaily {
					allocate = budgets.AllocatePacedRuntimeGrants
				}
				grants, err := allocate(workCtx, id, owner, state.requestID, grantSize(item, minRisk, development), now)
				if item.PaceDaily && errors.Is(err, lease.ErrInsufficientBudget) {
					// A closed pacing window is normal. Keep serving any remaining lease.
					continue
				}
				if err != nil {
					logger.Warn("runtime budget grant unavailable", slog.String("line_item", id), slog.Any("error", err))
					continue
				}
				allow := make([]bool, len(grants))
				for i, grant := range grants {
					allow[i], err = budgets.ClaimRuntimeInstall(workCtx, grant.LeaseID)
					if err != nil {
						break
					}
				}
				if err != nil {
					continue
				}
				if err := reserver.InstallRuntimeGrants(workCtx, grants, allow); err != nil {
					logger.Warn("runtime budget grant installation failed", slog.String("line_item", id), slog.Any("error", err))
					// Expired grants cannot be installed, and a lost-state grant
					// may not be refilled. Their SQL risk remains until grace.
					if !grants[0].ExpiresAt.After(now) {
						state.requestID = ""
					}
					continue
				}
				state.grants = grants
				state.requestID = ""
			}
		}()
	}
}
