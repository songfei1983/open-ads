//go:build frequencylive && budgetpair

package frequency

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
)

// issue is the only publication gate. There is no path from observation
// or retry to a fresh authorization. Even a lost COMMIT reply burns the attempt.
func (c *coordinator) issue(ctx context.Context, q Request, v permit, body [32]byte, want []lease.Demand) (result lease.Reservation, failure error) {
	var zero lease.Reservation
	id, e := preparedID(ctx, c.db, q, 7)
	if e != nil || body == ([32]byte{}) || !slices.Equal(want, c.demands(q, 7)) || c.enterPrepared(ctx, q, v, 7) != dualReady {
		return zero, ErrPlan
	}
	res, k, receipt := c.issueReceipt(ctx, q, id, want)
	if receipt == ([32]byte{}) {
		return zero, ErrPlan
	}

	tx, e := c.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return zero, ErrPlan
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			result, failure = zero, err
		}
	}()
	if lockGuard(ctx, tx, q, configHash(q)) != nil {
		return zero, ErrPlan
	}
	digest := v.digest(q.Subject)
	var one int
	if tx.QueryRowContext(ctx, `SELECT 1 FROM frequency_inbox WHERE tenant=? AND ticket=? AND digest=? AND hold_digest=?
 AND received AND consumed AND NOT closed FOR UPDATE`, fmt.Sprintf("%x", q.Tenant), fmt.Sprintf("%x", v.ticket), digest[:], k.hold[:]).Scan(&one) != nil {
		return zero, ErrPlan
	}
	if !changed(tx.ExecContext(ctx, `INSERT INTO fc_issue(tenant,opportunity,bid,reservation,ticket,receipt,request_hash,issued_at)
 SELECT a.tenant,a.opportunity,a.bid,a.reservation,a.ticket,a.receipt,?,UTC_TIMESTAMP(6)
 FROM fc_attempt a JOIN fc_hold h USING(tenant,opportunity,auction,imp,bid)
 JOIN frequency_inbox i ON i.tenant=LOWER(HEX(a.tenant)) AND i.ticket=LOWER(HEX(a.ticket))
 WHERE a.tenant=? AND a.opportunity=? AND a.bid=? AND a.ticket=? AND a.receipt=? AND a.reservation=?
 AND a.phase='ready' AND a.seal IS NULL AND a.risk=7 AND h.phase='held' AND h.receipt=a.hold_digest AND h.receipt=?
 AND i.until_us>UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000
 AND h.earliest>UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000000`, body[:], q.Tenant[:], q.Opportunity[:], q.Bid.Bid[:], v.ticket[:], receipt[:], id, k.hold[:])) || tx.Commit() != nil || !time.Now().Before(q.Earliest) || ctx.Err() != nil {
		return zero, ErrPlan
	}
	return res, nil
}

func (c *coordinator) issueReceipt(ctx context.Context, q Request, id string, want []lease.Demand) (lease.Reservation, attemptKey, [32]byte) {
	res, e := c.reader.LoadReservation(ctx, id)
	k, ok := c.key(q, 7)
	if !ok || e != nil {
		return lease.Reservation{}, attemptKey{}, [32]byte{}
	}
	k.reservation = id
	return res, k, receiptHash(k, res, want)
}
