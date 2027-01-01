//go:build frequencylive && budgetpair

package lease

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// ReturnFence identifies a persisted refusal. No field alone authorizes release.
type ReturnFence struct {
	Subject, Config, Hold, Ticket, Digest, Receipt, Seal [32]byte
	Opportunity, Auction, Imp, Bid                       [16]byte
	Generation, Policy                                   uint64
}

const refusal = `SELECT 1 FROM fc_guard g
 JOIN fc_attempt a ON a.tenant=g.tenant
 JOIN fc_prepared p ON p.tenant=a.tenant AND p.opportunity=a.opportunity
 AND p.reservation=a.reservation AND p.hold_digest=a.hold_digest AND p.risk=a.risk
 JOIN frequency_inbox i ON i.tenant=LOWER(HEX(a.tenant)) AND i.ticket=LOWER(HEX(a.ticket))
 AND i.hold_digest=a.hold_digest AND i.received=1 AND i.consumed=1
 WHERE g.tenant=UNHEX(?) AND g.subject_ref=? AND g.gen=? AND g.policy_ver=? AND g.config_hash=? AND g.frozen=0
 AND a.opportunity=? AND a.auction=? AND a.imp=? AND a.bid=? AND a.reservation=? AND a.risk=7
 AND a.phase='sealed' AND a.hold_digest=? AND a.ticket=? AND i.digest=? AND a.receipt=? AND a.seal=?
 AND NOT EXISTS(SELECT 1 FROM fc_hold h WHERE h.tenant=a.tenant AND h.opportunity=a.opportunity)
 FOR UPDATE`

// ReturnSynthetic permits one dispatch. A committed intent with no terminal
// receipt is unresolved indefinitely. Never retry a possibly sent EVAL.
func (a *ValkeyBudgetAllocator) ReturnSynthetic(ctx context.Context, db *sql.DB, r Reservation, f ReturnFence, lookup bool) bool {
	if sha256.Sum256(fmt.Appendf(nil, "synthetic/never-issued/v1/%x/%s/%x/%x", f.Hold, r.ID, f.Receipt, f.Ticket)) != f.Seal {
		return false
	}
	keys := a.returnKeys(r, f)
	if keys == nil {
		return false
	}
	check := func(tx *sql.Tx) bool {
		var one int
		return tx.QueryRowContext(ctx, refusal, a.tenant, f.Subject[:], f.Generation, f.Policy, f.Config[:], f.Opportunity[:], f.Auction[:], f.Imp[:], f.Bid[:], r.ID, f.Hold[:], f.Ticket[:], f.Digest[:], f.Receipt[:], f.Seal[:]).Scan(&one) == nil
	}
	if !lookup {
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			return false
		}
		defer rollbackTx(tx)
		if !check(tx) {
			return false
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO fc_return_intent VALUES(?,?)", r.ID, f.Seal[:]); e != nil || tx.Commit() != nil {
			return false
		}
	}
	// Revalidate and serialize against generation changes during dispatch.
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return false
	}
	defer rollbackTx(tx)
	var one int
	if !check(tx) || tx.QueryRowContext(ctx, "SELECT 1 FROM fc_return_intent WHERE reservation=? AND seal=?", r.ID, f.Seal[:]).Scan(&one) != nil {
		return false
	}
	return a.applyReturn(ctx, r, f, keys, lookup)
}
func (a *ValkeyBudgetAllocator) returnKeys(r Reservation, f ReturnFence) []string {
	if a.owner != "frequency-pair" || len(r.Demands) != 2 || len(r.LeaseIDs) != 2 || r.Outcome != "" || r.ActualMicros != 0 || !r.SettledAt.IsZero() {
		return nil
	}
	keys := []string{a.reservationKey(r.ID)}
	for _, d := range r.Demands {
		if d.AmountMicros != 7 || r.LeaseIDs[d.ScopeID] != SyntheticLeaseID(r.ID, d.ScopeID) {
			return nil
		}
		keys = append(keys, a.leaseKey(d.ScopeID, r.LeaseIDs[d.ScopeID]))
	}
	if keys[1] == keys[2] || !strings.HasSuffix(r.Demands[0].ScopeID, ":daily") || strings.TrimSuffix(r.Demands[0].ScopeID, ":daily")+":lifetime" != r.Demands[1].ScopeID {
		return nil
	}
	raw, err := json.Marshal(r)
	if err != nil || sha256.Sum256(fmt.Appendf(nil, "budget-pair/v1/%x/%s", f.Hold, raw)) != f.Receipt {
		return nil
	}
	return keys
}
func (a *ValkeyBudgetAllocator) applyReturn(ctx context.Context, r Reservation, f ReturnFence, keys []string, lookup bool) bool {
	fp := reservationFingerprint(r.Demands, r.LeaseIDs)
	encode := func() string {
		b, err := json.Marshal(struct {
			Fingerprint string      `json:"fingerprint"`
			Reservation Reservation `json:"reservation"`
		}{hex.EncodeToString(fp[:]), r})
		if err != nil {
			return ""
		}
		return string(b)
	}
	open := encode()
	r.Outcome = Outcome(fmt.Sprintf("never-issued-%x", f.Seal))
	terminal := encode()
	if open == "" || terminal == "" {
		return false
	}
	cmd := "EVAL"
	if lookup {
		cmd = "EVAL_RO"
		open = terminal
	}
	got, err := a.client.Do(ctx, cmd, returnCAS, "3", keys[0], keys[1], keys[2], open, terminal, a.owner, r.Demands[0].ScopeID, r.Demands[1].ScopeID, r.LeaseIDs[r.Demands[0].ScopeID], r.LeaseIDs[r.Demands[1].ScopeID], cmd)
	return err == nil && got == "returned"
}

// Only the isolated 100/7 profile without other outstanding reservations.
// Validate all fields before any mutation. The distinct terminal outcome
// also prevents ordinary notice settlement from consuming this reservation.
const returnCAS = `
if redis.call('GET',KEYS[1])~=ARGV[1] or redis.call('PTTL',KEYS[1])<=0 then return 'unknown' end
local available,held='93','7'
if ARGV[8]=='EVAL_RO' then available,held='100','0' end
local run=string.match(redis.call('INFO','server'),'run_id:(%x+)')
local t=redis.call('TIME')
local now=t[1]*1000+math.floor(t[2]/1000)
for i=2,3 do
 local v=redis.call('HMGET',KEYS[i],'server_run_id','owner_instance','scope_id','lease_id','available_micros','held_micros','expires_ms')
 if not run or v[1]~=run or v[2]~=ARGV[3] or v[3]~=ARGV[i+2] or v[4]~=ARGV[i+4]
 or v[5]~=available or v[6]~=held or tonumber(v[7] or '0')<=now or redis.call('PTTL',KEYS[i])<=0 then return 'unknown' end
end
if ARGV[8]=='EVAL_RO' then return 'returned' end
redis.call('SET',KEYS[1],ARGV[2],'KEEPTTL')
for i=2,3 do redis.call('HSET',KEYS[i],'available_micros',100,'held_micros',0) end
return 'returned'`

// SyntheticLeaseID isolates this one-attempt profile from shared grants.
func SyntheticLeaseID(id, scope string) string {
	h := sha256.Sum256([]byte("frequency-pair/v1/" + id + "/" + scope))
	return hex.EncodeToString(h[:16])
}
