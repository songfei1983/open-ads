//go:build frequencylive

package frequency

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
)

var errCapacity = errors.New("capacity unavailable")

func configHash(r Request) [32]byte {
	limits := slices.Clone(r.Limits)
	slices.SortFunc(limits, func(a, b Limit) int { return cmp.Compare(a.Level, b.Level) })
	return sha256.Sum256(fmt.Appendf(nil, "calendar/v1/%q/%v", r.Zone, limits))
}

// reserve is an isolated accounting experiment, never permission to bid.
// Every writer must first acquire the same tenant/subject guard.
func reservePlan(ctx context.Context, db *sql.DB, r Request, now time.Time, grant reservationGate) (result [32]byte, failure error) {
	var zero [32]byte
	p, err := Build(r)
	if grant == nil || err != nil || !validClock(now, p) {
		return zero, ErrPlan
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return zero, err
	}
	defer rollback(tx, &result, &failure)
	cfg := configHash(r)
	if err = lockGuard(ctx, tx, r, cfg); err != nil {
		return zero, err
	}
	frozen, err := expireUnknown(ctx, tx, r, now)
	if err != nil {
		return zero, err
	}
	if frozen {
		if err = tx.Commit(); err != nil {
			return zero, err
		}
		return zero, errCapacity
	}
	id := receiptID(r, p)
	replayed, err := lookup(ctx, tx, r, id)
	if err != nil {
		return zero, err
	}
	if replayed {
		return grant.replay(id)
	}
	if now.After(r.Earliest) {
		return zero, ErrPlan
	}
	return writeReservation(ctx, tx, r, p, id, grant)
}
func writeReservation(ctx context.Context, tx *sql.Tx, r Request, p Plan, id [32]byte, grant reservationGate) ([32]byte, error) {
	var zero [32]byte
	var err error
	if g, ok := grant.(hotPermit); ok {
		grant = g.reservationGate
		err = g.view.check(ctx, tx, r, p)
	} else {
		err = checkWindows(ctx, tx, r, p)
	}
	if err != nil {
		if gate, ok := grant.(interface {
			rejectCapacity(context.Context, *sql.Tx, Request, [32]byte) error
		}); ok && errors.Is(err, errCapacity) {
			return zero, gate.rejectCapacity(ctx, tx, r, id)
		}
		return zero, err
	}
	if err = insertPlan(ctx, tx, r, p, id); err != nil {
		return zero, err
	}
	if err = grant.consume(ctx, tx, r, id); err != nil {
		return zero, err
	}
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	return id, nil
}

func lockGuard(ctx context.Context, tx *sql.Tx, r Request, cfg [32]byte) error {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT gen=? AND policy_ver=? AND config_hash=? AND frozen=0
FROM fc_guard WHERE tenant=? AND subject_ref=? FOR UPDATE`, r.Generation, r.PolicyVersion, cfg[:], r.Tenant[:], r.Subject[:]).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrPlan
	}
	return nil
}

func expireUnknown(ctx context.Context, tx *sql.Tx, r Request, now time.Time) (bool, error) {
	_, err := tx.ExecContext(ctx, `UPDATE fc_hold SET phase='expired_pending'
WHERE tenant=? AND subject_ref=? AND phase='held' AND pending_at<=?`, r.Tenant[:], r.Subject[:], now.UnixNano())
	if err != nil {
		return false, err
	}
	var pending bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM fc_hold WHERE tenant=? AND subject_ref=? AND phase='expired_pending')`, r.Tenant[:], r.Subject[:]).Scan(&pending)
	return pending, err
}

func lookup(ctx context.Context, tx *sql.Tx, r Request, id [32]byte) (bool, error) {
	var digest []byte
	var status string
	err := tx.QueryRowContext(ctx, "SELECT receipt,phase FROM fc_hold WHERE tenant=? AND opportunity=?", r.Tenant[:], r.Opportunity[:]).Scan(&digest, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !bytes.Equal(digest, id[:]) || status != "held" {
		return false, ErrPlan
	}
	return true, nil
}

func checkWindows(ctx context.Context, tx *sql.Tx, r Request, p Plan) error {
	// An enrolled subject must never fall back to the accounting-only path.
	var one int
	if tx.QueryRowContext(ctx, "SELECT 1 FROM fc_guard WHERE tenant=? AND subject_ref=? AND hot_epoch IS NULL", r.Tenant[:], r.Subject[:]).Scan(&one) != nil {
		return errHot
	}
	counts, err := windowUsage(ctx, tx, p)
	if err != nil {
		return err
	}
	if !p.fits(counts) {
		return errCapacity
	}
	return nil
}
func windowUsage(ctx context.Context, tx *sql.Tx, p Plan) (map[Key]usage, error) {
	counts := make(map[Key]usage, len(p.holds))
	for _, h := range p.holds {
		k := h.Key
		u := usage{CurrentCap: h.Cap, Generation: h.Generation, Version: h.PolicyVersion}
		// Preserve every allocation. Only live holds and actual accepted windows count.
		err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fc_allocation a JOIN fc_hold h USING(tenant,opportunity)
WHERE a.tenant=? AND h.subject_ref=? AND a.lvl=? AND a.resource_id=? AND a.starts=? AND a.ends=?
AND (h.phase IN ('held','expired_pending') OR a.used=1)`,
			k.Tenant[:], k.Subject[:], k.Level, k.Resource[:], k.Start.Unix(), k.End.Unix()).Scan(&u.Active)
		if err != nil {
			return nil, err
		}
		counts[k] = u
	}
	return counts, nil
}

func insertPlan(ctx context.Context, tx *sql.Tx, r Request, p Plan, id [32]byte) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO fc_hold(tenant,opportunity,subject_ref,auction,imp,bid,gen,policy_ver,receipt,earliest,deadline,pending_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, r.Tenant[:], r.Opportunity[:], r.Subject[:], r.Auction[:], r.Imp[:], r.Bid.Bid[:], r.Generation, r.PolicyVersion, id[:], p.from.UnixNano(), p.until.UnixNano(), p.pending.UnixNano())
	if err != nil {
		return err
	}
	for _, h := range p.holds {
		k := h.Key
		_, err = tx.ExecContext(ctx, `INSERT INTO fc_allocation(tenant,opportunity,lvl,resource_id,starts,ends,cap_count)
VALUES(?,?,?,?,?,?,?)`, k.Tenant[:], r.Opportunity[:], k.Level, k.Resource[:], k.Start.Unix(), k.End.Unix(), h.Cap)
		if err != nil {
			return err
		}
	}
	return nil
}

func validClock(now time.Time, p Plan) bool {
	return now.Year() >= 1970 && now.Year() <= 2261 && p.pending.Year() <= 2261
}

func rollback(tx *sql.Tx, result *[32]byte, failure *error) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		*result = [32]byte{}
		*failure = errors.Join(*failure, err)
	}
}

func receiptID(r Request, p Plan) [32]byte {
	cfg := configHash(r)
	return sha256.Sum256(fmt.Appendf(nil, "hold/v2/%x/%v/%d/%d/%d/%d/%d/%d", cfg, r.Bid, r.Generation, r.PolicyVersion, p.from.UnixNano(), p.until.UnixNano(), p.pending.UnixNano(), r.Skew))
}

// inspect only reports a durable observation. Neither a match nor absence
// authorizes a new hold, a release, or a bid. One consistent SELECT.
func inspect(ctx context.Context, db *sql.DB, r Request) (string, error) {
	p, err := Build(r)
	if err != nil || p.pending.Year() > 2261 {
		return "", ErrPlan
	}
	cfg, id := configHash(r), receiptID(r, p)
	rows, err := db.QueryContext(ctx, `SELECT h.phase,a.lvl,a.resource_id,a.starts,a.ends,a.cap_count
FROM fc_hold h JOIN fc_guard g USING(tenant,subject_ref)
JOIN fc_allocation a ON a.tenant=h.tenant AND a.opportunity=h.opportunity
WHERE h.tenant=? AND h.subject_ref=? AND h.opportunity=? AND h.auction=? AND h.imp=? AND h.bid=?
AND h.gen=? AND h.policy_ver=? AND h.receipt=? AND h.earliest=? AND h.deadline=? AND h.pending_at=?
AND g.gen=h.gen AND g.policy_ver=h.policy_ver AND g.config_hash=? AND g.frozen=0
AND h.phase IN ('held','expired_pending') ORDER BY a.lvl,a.starts`,
		r.Tenant[:], r.Subject[:], r.Opportunity[:], r.Auction[:], r.Imp[:], r.Bid.Bid[:], r.Generation, r.PolicyVersion, id[:], p.from.UnixNano(), p.until.UnixNano(), p.pending.UnixNano(), cfg[:])
	if err != nil {
		return "", err
	}
	return inspectRows(rows, p)
}

func inspectRows(rows *sql.Rows, p Plan) (status string, err error) {
	defer func() {
		if e := rows.Close(); e != nil {
			status, err = "", e
		}
	}()
	i := 0
	for rows.Next() {
		var level Level
		var resource []byte
		var start, end int64
		var limit uint32
		if err = rows.Scan(&status, &level, &resource, &start, &end, &limit); err != nil {
			return "", err
		}
		if i >= len(p.holds) {
			return "", ErrPlan
		}
		h := p.holds[i]
		k := h.Key
		if level != k.Level || !bytes.Equal(resource, k.Resource[:]) || start != k.Start.Unix() || end != k.End.Unix() || limit != h.Cap {
			return "", ErrPlan
		}
		i++
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	if i == 0 {
		return "", sql.ErrNoRows
	}
	if i != len(p.holds) {
		return "", ErrPlan
	}
	return status, nil
}
