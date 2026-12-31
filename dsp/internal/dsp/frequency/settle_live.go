//go:build frequencylive

package frequency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// The trusted adapter must authenticate SSP origin, terminality and binding.
// There is deliberately no wire implementation or caller-supplied kind.
type authority interface {
	verified(context.Context, [32]byte, ID) (statement, error)
}
type statement struct {
	receipt
	Hold, Source [32]byte
}
type settler struct {
	db     *sql.DB
	source authority
}

type outcome struct {
	Phase              string
	Frozen, Correction bool
	MaxOverage         uint64
}

type fence struct {
	gen, version uint64
	frozen       bool
	limits       []Limit
}

func (s settler) consume(ctx context.Context, r Request, event ID) (result outcome, failure error) {
	p, err := Build(r)
	if err != nil || s.source == nil || event == (ID{}) || p.pending.Year() > 2261 {
		return outcome{}, ErrPlan
	}
	id := receiptID(r, p)
	fact, err := s.source.verified(ctx, id, event)
	if err != nil {
		return outcome{}, err
	}
	if !fact.bound(r, event, id) {
		return outcome{}, ErrPlan
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return outcome{}, err
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			result, failure = outcome{}, errors.Join(failure, e)
		}
	}()
	return consumeLocked(ctx, tx, r, p, fact)
}

func consumeLocked(ctx context.Context, tx *sql.Tx, r Request, p Plan, fact statement) (outcome, error) {
	g, err := currentFence(ctx, tx, r)
	if err != nil {
		return outcome{}, err
	}
	st, err := lockedPlan(ctx, tx, r, p, fact.Hold)
	if err != nil {
		return outcome{}, err
	}
	prev, err := readOutcome(ctx, tx, fact)
	if errors.Is(err, ErrPlan) {
		return outcome{}, quarantine(ctx, tx, fact)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return prev, err
	}
	if st.phase == committed || (st.phase == released && fact.Kind == noAcceptance) {
		return outcome{}, quarantine(ctx, tx, fact)
	}
	return writeSettlement(ctx, tx, g, st, fact)
}

func writeSettlement(ctx context.Context, tx *sql.Tx, g fence, st state, fact statement) (outcome, error) {
	next, changes, err := st.apply(fact.receipt)
	if err != nil {
		return outcome{}, err
	}
	out := outcome{Phase: "released", Frozen: g.frozen || next.anomaly, Correction: next.anomaly}
	if next.phase == committed {
		out.Phase = "committed"
	}
	for _, delta := range changes {
		over, e := commitWindow(ctx, tx, delta.Hold, g)
		if e != nil {
			return outcome{}, e
		}
		out.MaxOverage = max(out.MaxOverage, over)
		out.Frozen = out.Frozen || over > 0
	}
	if err = publishOutcome(ctx, tx, fact, g, out); err != nil {
		return outcome{}, err
	}
	if err = tx.Commit(); err != nil {
		return outcome{}, err
	}
	return out, nil
}

func (f statement) bound(r Request, event ID, id [32]byte) bool {
	return f.Proof == event && f.Hold == id && f.Source != ([32]byte{}) && f.Bid == r.Bid && f.Generation == r.Generation &&
		f.At.UTC().Year() >= 1970 && f.At.UTC().Year() <= 2261 && (f.Kind == accepted || f.Kind == noAcceptance)
}

func currentFence(ctx context.Context, tx *sql.Tx, r Request) (fence, error) {
	var g fence
	var data, hash []byte
	err := tx.QueryRowContext(ctx, `SELECT gen,policy_ver,frozen,limits_json,config_hash FROM fc_guard
WHERE tenant=? AND subject_ref=? FOR UPDATE`, r.Tenant[:], r.Subject[:]).Scan(&g.gen, &g.version, &g.frozen, &data, &hash)
	if err != nil {
		return g, err
	}
	if json.Unmarshal(data, &g.limits) != nil || g.gen < r.Generation || g.version < r.PolicyVersion {
		return g, ErrPlan
	}
	r.Limits = g.limits
	cfg := configHash(r)
	if !bytes.Equal(cfg[:], hash) {
		return g, ErrPlan
	}
	return g, nil
}

func lockedPlan(ctx context.Context, tx *sql.Tx, r Request, p Plan, id [32]byte) (state, error) {
	rows, err := tx.QueryContext(ctx, `SELECT h.phase,a.lvl,a.resource_id,a.starts,a.ends,a.cap_count
FROM fc_hold h JOIN fc_allocation a USING(tenant,opportunity)
WHERE h.tenant=? AND h.subject_ref=? AND h.opportunity=? AND h.auction=? AND h.imp=? AND h.bid=?
AND h.gen=? AND h.policy_ver=? AND h.receipt=? AND h.earliest=? AND h.deadline=? AND h.pending_at=?
ORDER BY a.lvl,a.starts FOR UPDATE`, r.Tenant[:], r.Subject[:], r.Opportunity[:], r.Auction[:], r.Imp[:], r.Bid.Bid[:], r.Generation, r.PolicyVersion, id[:], p.from.UnixNano(), p.until.UnixNano(), p.pending.UnixNano())
	if err != nil {
		return state{}, err
	}
	status, err := inspectRows(rows, p)
	if err != nil {
		return state{}, err
	}
	st := p.initial()
	switch status {
	case "held":
	case "expired_pending":
		st.phase = expiredPending
	case "released":
		st.phase = released
	case "committed":
		st.phase = committed
	default:
		return state{}, ErrPlan
	}
	return st, nil
}

func commitWindow(ctx context.Context, tx *sql.Tx, h Hold, g fence) (uint64, error) {
	k := h.Key
	var limit uint32
	for _, l := range g.limits {
		if l.Level == k.Level && l.Resource == k.Resource {
			limit = l.Cap
		}
	}
	// A removed limit must not erase accepted history. Zero freezes conservatively.
	var n uint64
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fc_allocation a JOIN fc_hold h USING(tenant,opportunity)
WHERE a.tenant=? AND h.subject_ref=? AND a.lvl=? AND a.resource_id=? AND a.starts=? AND a.ends=? AND a.used=1`,
		k.Tenant[:], k.Subject[:], k.Level, k.Resource[:], k.Start.Unix(), k.End.Unix()).Scan(&n)
	if err != nil {
		return 0, err
	}
	n++
	over := n - min(n, uint64(limit))
	res, err := tx.ExecContext(ctx, `UPDATE fc_allocation SET used=1,committed_after=?,cap_at_commit=?,overage=?
WHERE tenant=? AND opportunity=? AND lvl=? AND starts=? AND used=0`, n, limit, over, k.Tenant[:], h.ID.Opportunity[:], k.Level, k.Start.Unix())
	if err != nil {
		return 0, err
	}
	if changed, e := res.RowsAffected(); e != nil || changed != 1 {
		return 0, ErrPlan
	}
	return over, nil
}

func (f statement) digest() [32]byte {
	return sha256.Sum256(fmt.Appendf(nil, "terminal/v1/%v/%d/%x/%x/%x/%d/%d", f.Bid, f.Generation, f.Hold, f.Source, f.Proof, f.Kind, f.At.UnixNano()))
}

type factReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Historical observation only. Replaying a release after correction never
// restores capacity. An existing ID with a different digest is a conflict.
func readOutcome(ctx context.Context, db factReader, f statement) (outcome, error) {
	var out outcome
	var matches bool
	digest := f.digest()
	err := db.QueryRowContext(ctx, `SELECT opportunity=? AND source_digest=?,IF(kind='accepted','committed','released'),frozen,correction,max_overage
FROM fc_fact WHERE tenant=? AND event_id=?`, f.Opportunity[:], digest[:], f.Tenant[:], f.Proof[:]).Scan(&matches, &out.Phase, &out.Frozen, &out.Correction, &out.MaxOverage)
	if err != nil {
		return outcome{}, err
	}
	if !matches {
		return outcome{}, ErrPlan
	}
	return out, nil
}

func publishOutcome(ctx context.Context, tx *sql.Tx, f statement, g fence, out outcome) error {
	if out.Frozen && !g.frozen {
		if _, err := tx.ExecContext(ctx, "UPDATE fc_guard SET frozen=1 WHERE tenant=? AND subject_ref=?", f.Tenant[:], f.Subject[:]); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE fc_hold SET phase=? WHERE tenant=? AND opportunity=?", out.Phase, f.Tenant[:], f.Opportunity[:]); err != nil {
		return err
	}
	name := "accepted"
	if f.Kind == noAcceptance {
		name = "no_acceptance"
	}
	digest := f.digest()
	_, err := tx.ExecContext(ctx, `INSERT INTO fc_fact(tenant,event_id,opportunity,kind,source_digest,fact_at,correction,frozen,max_overage,guard_gen,guard_policy)
VALUES(?,?,?,?,?,?,?,?,?,?,?)`, f.Tenant[:], f.Proof[:], f.Opportunity[:], name, digest[:], f.At.UnixNano(), out.Correction, out.Frozen, out.MaxOverage, g.gen, g.version)
	return err
}

// Only an authenticated contradiction reaches here. Persist the attempt
// once and fence this subject without rewriting any original outcome.
func quarantine(ctx context.Context, tx *sql.Tx, f statement) error {
	digest := f.digest()
	_, err := tx.ExecContext(ctx, `INSERT INTO fc_conflict(tenant,attempt,event_id,opportunity)
VALUES(?,?,?,?) ON DUPLICATE KEY UPDATE attempt=attempt`, f.Tenant[:], digest[:], f.Proof[:], f.Opportunity[:])
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE fc_guard SET frozen=1 WHERE tenant=? AND subject_ref=?", f.Tenant[:], f.Subject[:]); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return ErrPlan
}
