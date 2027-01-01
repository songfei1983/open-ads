//go:build frequencylive && budgetpair && consentlive && frequencybridge

package lease

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// PinTerminal records a single observation while both original runtime leases
// are still readable. Neither a snapshot nor the grace cutoff allows release.
func (s *SQLBudgetStore) PinTerminal(ctx context.Context, a *ValkeyBudgetAllocator, r Reservation, f ReturnFence, issued bool) error {
	keys := a.returnKeys(r, f)
	if keys == nil || a.tenant != hex.EncodeToString(s.tenantID) {
		return ErrInvalidLease
	}
	tx, e := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return e
	}
	defer rollbackTx(tx)
	daily, life := r.LeaseIDs[r.Demands[0].ScopeID], r.LeaseIDs[r.Demands[1].ScopeID]
	var cutoff, expires time.Time
	spent := 0
	terminal := fmt.Sprintf("never-issued-%x", f.Seal)
	if issued {
		spent = 7
		terminal = string(OutcomeBillable)
	}
	cutoff, expires, e = s.lockTerminal(ctx, tx, r, f, spent, daily, life)
	if e != nil || !time.Now().Before(expires) {
		return ErrInvalidLease
	}
	fp := reservationFingerprint(r.Demands, r.LeaseIDs)
	got, e := a.client.Do(ctx, "EVAL_RO", terminalRuntime, "3", keys[0], keys[1], keys[2], r.ID, hex.EncodeToString(fp[:]), terminal, fmt.Sprint(spent), fmt.Sprint(100-spent), r.Demands[0].ScopeID, r.Demands[1].ScopeID, daily, life, fmt.Sprint(expires.UnixMilli()))
	run, ok := got.(string)
	if e != nil || !ok || len(run) != 40 {
		return ErrRuntimePending
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO fc_terminal_evidence(tenant,reservation,opportunity,generation,policy,hold_digest,receipt,terminal,daily,lifetime,spent,runtime_run,not_before)
 VALUES(?,?,?,?,?,?,?,?,UNHEX(?),UNHEX(?),?,?,?)`, s.tenantID, r.ID, f.Opportunity[:], f.Generation, f.Policy, f.Hold[:], f.Receipt[:], f.Seal[:], daily, life, spent, run, cutoff)
	if e != nil {
		return e
	}
	return tx.Commit()
}

func (s *SQLBudgetStore) lockTerminal(ctx context.Context, tx *sql.Tx, r Reservation, f ReturnFence, spent int, daily, life string) (time.Time, time.Time, error) {
	res, err := normalizeUUIDBytes(r.ID)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	var cutoff, expires time.Time
	line, _, _ := strings.Cut(r.Demands[0].ScopeID, ":")
	query := terminalPair + sealedProof
	if spent == 7 {
		query = terminalPair + paidProof
	}
	e := tx.QueryRowContext(ctx, query+" FOR UPDATE", s.tenantID, f.Subject[:], f.Generation, f.Policy, f.Config[:], f.Opportunity[:], f.Auction[:], f.Imp[:], f.Bid[:], r.ID, f.Hold[:], f.Ticket[:], f.Digest[:], f.Receipt[:], line, daily, life, spent, spent, f.Seal[:], res).Scan(&cutoff, &expires)

	return cutoff, expires, e
}

const terminalPair = `SELECT GREATEST(d.settlement_grace_until,l.settlement_grace_until),d.expires_at
 FROM fc_guard g JOIN fc_attempt a ON g.tenant=a.tenant
 JOIN fc_prepared p ON p.tenant=a.tenant AND p.opportunity=a.opportunity AND p.reservation=a.reservation AND p.hold_digest=a.hold_digest AND p.risk=a.risk
 JOIN frequency_inbox i ON i.tenant=LOWER(HEX(a.tenant)) AND i.ticket=LOWER(HEX(a.ticket)) AND i.hold_digest=a.hold_digest
 JOIN budget_lease d ON d.tenant_id=a.tenant AND d.line_item_id=p.line_id AND d.budget_scope='daily'
 JOIN budget_lease l ON l.tenant_id=a.tenant AND l.line_item_id=p.line_id AND l.budget_scope='lifetime'
 JOIN budget_account da ON da.tenant_id=d.tenant_id AND da.line_item_id=d.line_item_id AND da.budget_scope=d.budget_scope AND da.period_start=d.period_start
 JOIN budget_account la ON la.tenant_id=l.tenant_id AND la.line_item_id=l.line_item_id AND la.budget_scope=l.budget_scope AND la.period_start=l.period_start
 WHERE g.tenant=? AND g.subject_ref=? AND g.gen=? AND g.policy_ver=? AND g.config_hash=? AND NOT g.frozen
 AND a.opportunity=? AND a.auction=? AND a.imp=? AND a.bid=? AND a.reservation=? AND a.hold_digest=? AND a.ticket=? AND i.digest=? AND a.receipt=?
 AND i.received AND i.closed AND i.consumed AND a.risk=7 AND p.line_id=UNHEX(?) AND d.lease_id=UNHEX(?) AND l.lease_id=UNHEX(?)
 AND d.owner_instance='frequency-pair' AND l.owner_instance=d.owner_instance AND d.status='active' AND l.status='active'
 AND d.runtime_managed AND l.runtime_managed AND d.runtime_install_attempted AND l.runtime_install_attempted
 AND d.amount_micros=100 AND l.amount_micros=100 AND d.held_micros=100-? AND l.held_micros=d.held_micros
 AND da.leased_micros=d.held_micros AND la.leased_micros=l.held_micros AND da.spent_micros=? AND la.spent_micros=da.spent_micros
 AND da.budget_limit_micros=100 AND la.budget_limit_micros=100 AND l.expires_at=d.expires_at
 AND l.settlement_grace_until=d.settlement_grace_until AND d.settlement_grace_until=d.expires_at+INTERVAL 15 MINUTE
 AND NOT EXISTS(SELECT 1 FROM fc_prepared other WHERE other.tenant=p.tenant AND other.line_id=p.line_id AND other.reservation<>p.reservation)
 `

const sealedProof = `AND a.phase='sealed' AND a.seal=?
 AND NOT EXISTS(SELECT 1 FROM budget_reservation_settlement WHERE tenant_id=a.tenant AND reservation_id=?)
 AND NOT EXISTS(SELECT 1 FROM fc_issue WHERE tenant=a.tenant AND opportunity=a.opportunity)
 AND NOT EXISTS(SELECT 1 FROM fc_hold WHERE tenant=a.tenant AND opportunity=a.opportunity)
 AND EXISTS(SELECT 1 FROM fc_return_checkpoint c JOIN fc_return_intent z USING(reservation,seal)
 WHERE c.tenant=a.tenant AND c.reservation=a.reservation AND c.seal=a.seal AND c.generation=g.gen AND c.daily=d.lease_id AND c.lifetime=l.lease_id)`

const paidProof = `AND a.phase='ready' AND EXISTS(
 SELECT 1 FROM fc_issue x JOIN fc_hold h USING(tenant,opportunity,bid) JOIN fc_fact f USING(tenant,opportunity)
 JOIN dsp_delivery_event e ON e.tenant_id=f.tenant AND e.event_id=f.event_id
 JOIN advertiser_spend_ledger b ON b.tenant_id=e.tenant_id AND b.source_event_id=e.event_id AND b.line_item_id=e.line_item_id
 WHERE f.source_digest=? AND x.tenant=a.tenant AND x.opportunity=a.opportunity AND x.bid=a.bid AND x.receipt=a.receipt
 AND x.ticket=a.ticket AND x.reservation=a.reservation AND h.receipt=a.hold_digest AND h.gen=g.gen AND h.policy_ver=g.policy_ver
 AND h.phase='committed' AND f.kind='accepted' AND NOT f.correction AND NOT f.frozen AND h.subject_ref=g.subject_ref
 AND e.line_item_id=p.line_id AND UNHEX(e.bid_id)=a.bid AND UNHEX(e.auction_id)=a.auction AND UNHEX(e.imp_id)=a.imp
 AND e.amount_micros=7 AND b.amount_micros=7 AND b.entry_type='billable' AND b.currency='USD'
 AND 2=(SELECT COUNT(*) FROM budget_reservation_settlement r WHERE r.tenant_id=e.tenant_id AND r.reservation_id=?
 AND r.source_event_key=e.source_event_key AND r.lease_id=IF(r.budget_scope='daily',d.lease_id,l.lease_id)
 AND r.period_start=IF(r.budget_scope='daily',d.period_start,l.period_start) AND r.budget_scope IN ('daily','lifetime') AND r.outcome='billable' AND r.reserved_max_micros=7 AND r.actual_amount_micros=7 AND r.currency='USD'))`

const terminalRuntime = `
local raw=redis.call('GET',KEYS[1])
if not raw or redis.call('PTTL',KEYS[1])<=0 then return 'unknown' end
local record=cjson.decode(raw)
local r=record.reservation
if ARGV[4]=='7' and (not r.settled_at or r.settled_at=='0001-01-01T00:00:00Z') then return 'unknown' end
if record.fingerprint~=ARGV[2] or r.id~=ARGV[1] or r.outcome~=ARGV[3] or tostring(r.actual_micros)~=ARGV[4] or #r.demands~=2 then return 'unknown' end
local run=string.match(redis.call('INFO','server'),'run_id:(%x+)')
local t=redis.call('TIME')
for i=2,3 do
 local v=redis.call('HMGET',KEYS[i],'server_run_id','owner_instance','scope_id','lease_id','available_micros','held_micros','expires_ms')
 local demand=r.demands[i-1]
 if not run or v[1]~=run or v[2]~='frequency-pair' or v[3]~=ARGV[i+4] or v[4]~=ARGV[i+6]
 or demand.scope_id~=v[3] or demand.amount_micros~=7 or r.lease_ids[v[3]]~=v[4]
 or v[5]~=ARGV[5] or v[6]~='0' or v[7]~=ARGV[10] or tonumber(v[7] or '0')<=t[1]*1000+math.floor(t[2]/1000)
 or redis.call('PTTL',KEYS[i])<=0 then return 'unknown' end
end
return run`
