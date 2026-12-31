//go:build frequencylive

package frequency

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"time"
)

// Only the authenticated receiver supplies these coordinates. The DB pins
// both the exact disclosed bytes and the independently registered hold.
type permit struct{ ticket, binding [32]byte }

func (v permit) digest(subject [32]byte) [32]byte {
	return sha256.Sum256(fmt.Appendf(nil, `{"purpose":"frequency","v":1,"ref":"%x","binding":"%x"}`, subject, v.binding))
}

func (v permit) reserve(ctx context.Context, db *sql.DB, r Request, now time.Time) ([32]byte, error) {
	if v.ticket == ([32]byte{}) || v.binding == ([32]byte{}) {
		return [32]byte{}, ErrPlan
	}
	return reservePlan(ctx, db, r, now, &v)
}

// The guard is already locked. Close takes only the inbox row. Sample
// primary time in a separate statement AFTER any wait for that row.
func (v permit) consume(ctx context.Context, tx *sql.Tx, r Request, id [32]byte) error {
	tenant, key := fmt.Sprintf("%x", r.Tenant), fmt.Sprintf("%x", v.ticket)
	digest := v.digest(r.Subject)
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM frequency_inbox
 WHERE tenant=? AND ticket=? AND digest=? AND hold_digest=?
 AND received=1 AND closed=0 AND consumed=0 FOR UPDATE`, tenant, key, digest[:], id[:]).Scan(&one)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE frequency_inbox SET consumed=1
 WHERE tenant=? AND ticket=? AND until_us>UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000`, tenant, key)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return ErrPlan
	}
	return nil
}

type reservationGate interface {
	consume(context.Context, *sql.Tx, Request, [32]byte) error
	replay([32]byte) ([32]byte, error)
}

func (permit) replay([32]byte) ([32]byte, error) { return [32]byte{}, ErrPlan }
