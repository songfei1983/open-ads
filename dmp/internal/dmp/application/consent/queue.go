//go:build consentlive && reportlive

package consent

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"time"
)

// One immutable assignment per worker. The queue supplies the epoch, never
// a destination, credential or resource name. Claim rechecks eligibility.
type eraseQueue struct {
	a              *Synthetic
	subject, scope string
	key            ed25519.PublicKey
	exchange       exchangeErase
	paired         bool
}

func (q eraseQueue) step(ctx context.Context) error {
	return q.stepAction(ctx, EraseMetrics)
}
func (q eraseQueue) stepAction(ctx context.Context, action Action) error {
	k := TaskKey{Tenant: q.a.authority.tenant, SubjectRef: q.subject, Scope: q.scope, Action: action}
	err := q.a.db.QueryRowContext(ctx, `SELECT w.deny_epoch FROM synthetic_withdrawal_task w
 JOIN synthetic_consent c USING (tenant,subject_ref,deny_epoch)
 WHERE w.tenant=? AND w.subject_ref=? AND w.scope_digest=? AND w.action=?
 AND (w.paired_ticket IS NOT NULL)=? AND w.state='pending' AND c.denied=1 AND c.deny_requested=1 LIMIT 1`, k.Tenant, k.SubjectRef, k.Scope, k.Action, q.paired).Scan(&k.DenyEpoch)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if q.paired {
		return q.a.executePairedErase(ctx, k, q.key, q.exchange)
	}
	return q.a.executeErase(ctx, k, q.key, q.exchange)
}

func (q eraseQueue) run(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		return ErrDenied
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		err := q.step(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && !errors.Is(err, ErrPending) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
