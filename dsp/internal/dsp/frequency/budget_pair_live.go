//go:build frequencylive && (budgetpair || frequencybridge)

package frequency

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

// One synthetic seat. No settlement client, fallback, or publication path.
type coordinator struct {
	hot           *hotView
	db            *sql.DB
	tenant        ID
	budget        *lease.ValkeyReserver
	reader        *lease.ValkeyBudgetAllocator
	dedicatedLine ID // Only for campaign caps spanning independent financial lines.
}

func newCoordinator(db *sql.DB, client *valkey.Client, tenant ID) (*coordinator, error) {
	a, e := lease.NewValkeyBudgetAllocator(client, fmt.Sprintf("%x", tenant), "frequency-pair")
	if e != nil {
		return nil, e
	}
	b, e := lease.NewValkeyReserver(a, 5*time.Minute, 11*time.Minute, time.Second, nil)
	if e != nil {
		return nil, e
	}
	return &coordinator{db: db, tenant: tenant, budget: b, reader: a}, nil
}

// Synthetic fixed daily+lifetime profile, ordered as in the budget receipt.
func risks(r Request, risk domain.Micros) []lease.Demand {
	for _, l := range r.Limits {
		if l.Level == LineItem {
			return lineDemands(l.Resource, risk)
		}
	}
	return nil
}

func (c *coordinator) demands(r Request, risk domain.Micros) []lease.Demand {
	if c.dedicatedLine == (ID{}) {
		return risks(r, risk)
	}
	// A dedicated budget line must never override an explicit line cap.
	if len(r.Limits) != 2 || r.Limits[0].Level != Advertiser || r.Limits[1].Level != Campaign {
		return nil
	}
	return lineDemands(c.dedicatedLine, risk)
}

func lineDemands(line ID, risk domain.Micros) []lease.Demand {
	prefix := fmt.Sprintf("%x:", line)
	return []lease.Demand{{ScopeID: prefix + "daily", AmountMicros: risk}, {ScopeID: prefix + "lifetime", AmountMicros: risk}}
}

func (c *coordinator) key(r Request, risk domain.Micros) (attemptKey, bool) {
	p, e := Build(r)
	if e != nil || !validClock(time.Now(), p) || r.Tenant != c.tenant || risk <= 0 || len(c.demands(r, risk)) == 0 {
		return attemptKey{}, false
	}
	return attemptKey{r.Generation, r.PolicyVersion, r.Bid, "", receiptID(r, p)}, true
}

// Called only by the unique durable intent winner.
func (c *coordinator) enterClaimed(ctx context.Context, r Request, v permit, risk domain.Micros, k attemptKey) admissionStep {
	want := c.demands(r, risk)
	res, err := c.budget.ReserveForBid(ctx, k.reservation, want, time.Now().UTC())
	if err != nil {
		return observeOnly
	}
	receipt := receiptHash(k, res, want)
	if receipt == ([32]byte{}) || !c.exact(ctx, k, want, receipt) {
		return observeOnly
	}
	if !changed(c.db.ExecContext(ctx, "UPDATE fc_attempt SET receipt=? WHERE reservation=? AND phase='pending' AND receipt IS NULL", receipt[:], k.reservation)) {
		return observeOnly
	}
	g := pairedGate{v, budgetResult{k, confirmed, receipt}}
	var gate reservationGate = g
	if c.hot != nil {
		gate = hotPermit{g, *c.hot}
	}
	id, err := reservePlan(ctx, c.db, r, time.Now().UTC(), gate)
	if errors.Is(err, errSealed) {
		return c.review(ctx, r, risk)
	}
	if err != nil || id != k.hold || !c.exact(ctx, k, want, receipt) || !time.Now().Before(r.Earliest) {
		return observeOnly
	}
	return coordinate(k, g.b, frequencyResult{k, confirmed}, nil)
}

func changed(res sql.Result, e error) bool {
	if e != nil {
		return false
	}
	n, e := res.RowsAffected()
	return e == nil && n == 1
}
func receiptHash(k attemptKey, res lease.Reservation, want []lease.Demand) [32]byte {
	if res.ID != k.reservation || !slices.Equal(res.Demands, want) || res.Outcome != "" || res.ActualMicros != 0 || !res.SettledAt.IsZero() || len(res.LeaseIDs) != len(want) {
		return [32]byte{}
	}
	for _, d := range want {
		if res.LeaseIDs[d.ScopeID] == "" {
			return [32]byte{}
		}
	}
	b, e := json.Marshal(res)
	if e != nil {
		return [32]byte{}
	}
	return sha256.Sum256(fmt.Appendf(nil, "budget-pair/v1/%x/%s", k.hold, b))
}
func (c *coordinator) exact(ctx context.Context, k attemptKey, want []lease.Demand, hash [32]byte) bool {
	res, e := c.reader.LoadReservation(ctx, k.reservation)
	return e == nil && hash != ([32]byte{}) && receiptHash(k, res, want) == hash
}

type pairedGate struct {
	permit
	b budgetResult
}

var errSealed = errors.New("capacity refusal sealed")

func (g pairedGate) consume(ctx context.Context, tx *sql.Tx, r Request, id [32]byte) error {
	return g.finish(ctx, tx, r, id, "ready", nil)
}
func (g pairedGate) finish(ctx context.Context, tx *sql.Tx, r Request, id [32]byte, phase string, seal []byte) error {
	if err := g.permit.consume(ctx, tx, r, id); err != nil {
		return err
	}
	if !changed(tx.ExecContext(ctx, `UPDATE fc_attempt SET phase=?,seal=?
 WHERE reservation=? AND ticket=? AND hold_digest=? AND receipt=? AND phase='pending'`, phase, seal, g.b.key.reservation, g.ticket[:], id[:], g.b.receipt[:])) {
		return ErrPlan
	}
	return nil
}

func sealID(k attemptKey, receipt, ticket [32]byte) [32]byte {
	return sha256.Sum256(fmt.Appendf(nil, "synthetic/never-issued/v1/%x/%s/%x/%x", k.hold, k.reservation, receipt, ticket))
}

// Only reached under the guard after a definitive capacity refusal, never
// after uncertain expiry, stale generation, lost commit or permit failure.
func (g pairedGate) rejectCapacity(ctx context.Context, tx *sql.Tx, r Request, id [32]byte) error {
	seal := sealID(g.b.key, g.b.receipt, g.ticket)
	if e := g.finish(ctx, tx, r, id, "sealed", seal[:]); e != nil {
		return e
	}
	if e := tx.Commit(); e != nil {
		return e
	}
	return errSealed
}

// Recovery cannot return dualReady. The SQL authority proves non-issuance
// only within this isolated writer. Recheck the still-open budget receipt.
func (c *coordinator) review(ctx context.Context, r Request, risk domain.Micros) admissionStep {
	k, ok := c.key(r, risk)
	if !ok {
		return observeOnly
	}
	var raw, proof, ticket []byte
	e := c.db.QueryRowContext(ctx, `SELECT a.reservation,a.receipt,a.seal,a.ticket FROM fc_attempt a
JOIN frequency_inbox i ON i.tenant=LOWER(HEX(a.tenant)) AND i.ticket=LOWER(HEX(a.ticket))
 AND i.received=1 AND i.consumed=1 AND i.hold_digest=a.hold_digest
WHERE a.tenant=? AND a.opportunity=? AND a.auction=? AND a.imp=? AND a.bid=?
 AND a.hold_digest=? AND a.risk=? AND a.phase='sealed'
 AND NOT EXISTS(SELECT 1 FROM fc_hold h WHERE h.tenant=a.tenant AND h.opportunity=a.opportunity)`,
		r.Tenant[:], r.Opportunity[:], r.Auction[:], r.Imp[:], r.Bid.Bid[:], k.hold[:], risk).Scan(&k.reservation, &raw, &proof, &ticket)
	if e != nil || len(raw) != 32 || len(proof) != 32 || len(ticket) != 32 {
		return observeOnly
	}
	receipt, seal := [32]byte(raw), [32]byte(proof)
	if sealID(k, receipt, [32]byte(ticket)) != seal || !c.exact(ctx, k, c.demands(r, risk), receipt) {
		return observeOnly
	}
	return coordinate(k, budgetResult{k, confirmed, receipt}, frequencyResult{k, refused}, &neverIssued{k, receipt, seal})
}
