//go:build frequencylive && budgetpair && consentlive && frequencybridge

package lease

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"
)

// DedicatedStop is opaque. Only the isolated post-worker supervisor creates it.
type DedicatedStop struct {
	r                Reservation
	f                ReturnFence
	daily, life, run string
	spent            int
	cutoff           time.Time
}

// StopDedicated is run after the one issuer and the sender have exited.
// No SQL release on lost cache acknowledgment or uncertain stop commit.
func (s *SQLBudgetStore) StopDedicated(ctx context.Context, a *ValkeyBudgetAllocator, supply *sql.DB, r Reservation, f ReturnFence) (DedicatedStop, error) {
	keys := a.returnKeys(r, f)
	if keys == nil || a.tenant != hex.EncodeToString(s.tenantID) || supply == nil {
		return DedicatedStop{}, ErrInvalidLease
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return DedicatedStop{}, e
	}
	defer rollbackTx(tx)
	x := DedicatedStop{r: r, f: f, daily: r.LeaseIDs[r.Demands[0].ScopeID], life: r.LeaseIDs[r.Demands[1].ScopeID]}
	e = tx.QueryRowContext(ctx, `SELECT runtime_run,spent,not_before FROM fc_terminal_evidence
 WHERE tenant=? AND reservation=? AND opportunity=? AND generation=? AND policy=? AND hold_digest=? AND receipt=?
 AND terminal=? AND daily=UNHEX(?) AND lifetime=UNHEX(?) FOR UPDATE`, s.tenantID, r.ID, f.Opportunity[:], f.Generation, f.Policy, f.Hold[:], f.Receipt[:], f.Seal[:], x.daily, x.life).Scan(&x.run, &x.spent, &x.cutoff)
	if e != nil {
		return DedicatedStop{}, ErrInvalidLease
	}
	cutoff, expires, e := s.lockTerminal(ctx, tx, r, f, x.spent, x.daily, x.life)
	if e != nil || !x.cutoff.Equal(cutoff) || !time.Now().Before(expires) {
		return DedicatedStop{}, ErrInvalidLease
	}
	event, err := s.sourceClosed(ctx, tx, supply, x)
	if err != nil {
		return DedicatedStop{}, err
	}
	if !a.stopPair(ctx, x, keys, expires) {
		return DedicatedStop{}, ErrRuntimePending
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO fc_worker_stop VALUES(?,?,UNHEX(?),UNHEX(?),?,?,?)`, s.tenantID, r.ID, x.daily, x.life, f.Seal[:], x.run, event)
	if e != nil {
		return DedicatedStop{}, e
	}
	if e = tx.Commit(); e != nil {
		return DedicatedStop{}, e
	}
	return x, nil
}

func (s *SQLBudgetStore) sourceClosed(ctx context.Context, tx *sql.Tx, supply *sql.DB, x DedicatedStop) ([]byte, error) {
	f := x.f
	if x.spent == 0 {
		// lockTerminal already matched the never-issued seal and absence of an issue.
		var n int
		if supply.QueryRowContext(ctx, "SELECT COUNT(*) FROM fc_gate WHERE tenant_id=? AND (opportunity=? OR hold_ref=?)", s.tenantID, f.Opportunity[:], f.Hold[:]).Scan(&n) != nil || n != 0 {
			return nil, ErrRuntimePending
		}
		return nil, nil
	}
	var event, source []byte
	var at int64
	err := tx.QueryRowContext(ctx, `SELECT f.event_id,f.fact_at,e.source_event_key FROM fc_fact f JOIN dsp_delivery_event e
 ON e.tenant_id=f.tenant AND e.event_id=f.event_id WHERE f.tenant=? AND f.opportunity=? AND f.kind='accepted' AND f.source_digest=?`, s.tenantID, f.Opportunity[:], f.Seal[:]).Scan(&event, &at, &source)
	if err != nil {
		return nil, ErrRuntimePending
	}
	var one int
	err = supply.QueryRowContext(ctx, `SELECT 1 FROM fc_gate g JOIN fc_acceptance a USING(tenant_id,opportunity,hold_ref,gen,policy_ver,binding)
 JOIN ssp_billable_outbox b ON b.tenant_id=a.tenant_id AND b.event_id=a.event_id AND b.source_event_key=g.source_key
 WHERE g.tenant_id=? AND g.opportunity=? AND g.hold_ref=? AND g.gen=? AND g.policy_ver=? AND g.writer IS NULL
 AND a.event_id=? AND a.accepted_ns=? AND g.source_key=? AND a.accepted_ns<g.deadline_ns
 AND UNHEX(b.auction_id)=? AND UNHEX(b.imp_id)=? AND UNHEX(b.bid_id)=?
 AND b.status='delivered' AND b.published_at IS NOT NULL AND b.last_http_status=204 AND b.resolved_at IS NULL
 AND b.amount_micros=7 AND b.currency='USD'`, s.tenantID, f.Opportunity[:], f.Hold[:], f.Generation, f.Policy, event, at, source, f.Auction[:], f.Imp[:], f.Bid[:]).Scan(&one)
	if err != nil {
		return nil, ErrRuntimePending
	}
	return event, nil
}

func (a *ValkeyBudgetAllocator) stopPair(ctx context.Context, x DedicatedStop, keys []string, expires time.Time) bool {
	r := x.r
	terminal := fmt.Sprintf("never-issued-%x", x.f.Seal)
	if x.spent == 7 {
		terminal = string(OutcomeBillable)
	}
	fp := reservationFingerprint(r.Demands, r.LeaseIDs)
	result, e := a.client.Do(ctx, "EVAL", stopRuntime, "3", keys[0], keys[1], keys[2], r.ID, hex.EncodeToString(fp[:]), terminal, fmt.Sprint(x.spent), fmt.Sprint(100-x.spent), r.Demands[0].ScopeID, r.Demands[1].ScopeID, x.daily, x.life, fmt.Sprint(expires.UnixMilli()), x.run)
	return e == nil && result == "stopped"
}

const stopRuntime = `
local function inspect()
` + terminalRuntime + `
end
if inspect()~=ARGV[11] then return 'unknown' end
for i=2,3 do
 redis.call('HSET',KEYS[i],'available_micros',0,'expires_ms',0,'server_run_id','stopped')
end
return 'stopped'`

// RetireDedicated takes an isolated test clock. Both constraints must transition
// together, with no change to spend, source events or historical reservations.
func (s *SQLBudgetStore) RetireDedicated(ctx context.Context, x DedicatedStop, now time.Time) error {
	if x.r.ID == "" || now.Before(x.cutoff) || now.Location() != time.UTC {
		return ErrInvalidLease
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer rollbackTx(tx)
	cutoff, _, e := s.lockTerminal(ctx, tx, x.r, x.f, x.spent, x.daily, x.life)
	if e != nil || !cutoff.Equal(x.cutoff) {
		return ErrInvalidLease
	}
	n := 100 - x.spent
	result, e := tx.ExecContext(ctx, `INSERT INTO fc_retired SELECT tenant,reservation,?,CONNECTION_ID(),? FROM fc_worker_stop
 WHERE tenant=? AND reservation=? AND daily=UNHEX(?) AND lifetime=UNHEX(?) AND terminal=? AND run_id=? AND (source_event IS NULL)=?`,
		n, now, s.tenantID, x.r.ID, x.daily, x.life, x.f.Seal[:], x.run, x.spent == 0)
	if !retireRows(result, e, 1) {
		return ErrInvalidLease
	}
	result, e = tx.ExecContext(ctx, `UPDATE budget_account a JOIN budget_lease l USING(tenant_id,line_item_id,budget_scope,period_start)
 SET a.leased_micros=a.leased_micros-?,a.version=a.version+1,a.updated_at=UTC_TIMESTAMP(6)
 WHERE l.tenant_id=? AND l.lease_id IN(UNHEX(?),UNHEX(?)) AND a.leased_micros=? AND a.spent_micros=?`, n, s.tenantID, x.daily, x.life, n, x.spent)
	if !retireRows(result, e, 2) {
		return ErrInvalidLease
	}
	result, e = tx.ExecContext(ctx, `UPDATE budget_lease SET held_micros=0,status='expired'
 WHERE tenant_id=? AND lease_id IN(UNHEX(?),UNHEX(?)) AND status='active' AND held_micros=? AND settlement_grace_until<=?`, s.tenantID, x.daily, x.life, n, now)
	if !retireRows(result, e, 2) {
		return ErrInvalidLease
	}
	return tx.Commit()
}

func retireRows(result sql.Result, e error, want int64) bool {
	if e != nil {
		return false
	}
	n, err := result.RowsAffected()
	return err == nil && n == want
}

// DedicatedRetired is the only retry after an uncertain commit.
func (s *SQLBudgetStore) DedicatedRetired(ctx context.Context, x DedicatedStop) bool {
	var one int
	return s.db.QueryRowContext(ctx, `SELECT 1 FROM fc_retired r JOIN fc_worker_stop w USING(tenant,reservation)
 JOIN fc_terminal_evidence t USING(tenant,reservation,daily,lifetime,terminal)
 WHERE r.tenant=? AND r.reservation=? AND t.generation=? AND t.policy=? AND t.hold_digest=? AND t.receipt=? AND t.terminal=?
 AND w.run_id=? AND w.daily=UNHEX(?) AND w.lifetime=UNHEX(?) AND r.released=100-t.spent AND r.observed_at>=t.not_before`,
		s.tenantID, x.r.ID, x.f.Generation, x.f.Policy, x.f.Hold[:], x.f.Receipt[:], x.f.Seal[:], x.run, x.daily, x.life).Scan(&one) == nil
}
