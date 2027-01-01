//go:build targetinglive

package control

import (
	"context"
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
)

// Trusted synthetic control-plane only. This capability permits observation
// of coarse matching, never identity access, a bid, or a frequency exemption.
const coarseV1 = "coarse-preview/v1"

func (s *SQLStore) enablePreview(ctx context.Context, p *approvedPreview, key tg.Edition, capability string) error {
	if p == nil || len(p.lines) == 0 || key != p.key || key.Tenant != tg.ID(s.tenantID) || capability != coarseV1 {
		return tg.ErrPolicy
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer rollbackTx(tx)
	if !s.matchPreview(ctx, p, tx) {
		return tg.ErrPolicy
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO synthetic_preview_rollout(tenant,manifest_clock,edition,capability,paused)
 VALUES(?,?,UNHEX(?),?,FALSE)`, s.tenantID, p.lines[0].stamp.Clock, key.Manifest, capability)
	if e != nil {
		return e
	}
	return tx.Commit()
}

// Pausing wins in either order, including before a delayed enable. Explicit
// reactivation requires a new published manifest and fresh approval checks.
func (s *SQLStore) pausePreview(ctx context.Context, p *approvedPreview) error {
	if p == nil || len(p.lines) == 0 || p.key.Tenant != tg.ID(s.tenantID) {
		return tg.ErrPolicy
	}
	_, e := s.db.ExecContext(ctx, `INSERT INTO synthetic_preview_rollout(tenant,manifest_clock,edition,capability,paused)
 VALUES(?,?,UNHEX(?),?,TRUE) ON DUPLICATE KEY UPDATE paused=TRUE`, s.tenantID, p.lines[0].stamp.Clock, p.key.Manifest, coarseV1)
	return e
}
