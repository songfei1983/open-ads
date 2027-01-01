//go:build frequencylive && (budgetpair || frequencybridge)

package frequency

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
)

// Generate both IDs inside the DSP before revealing the hold digest. The
// domain-separated bid commits to the private reservation and amount.
func withBudgetID(r Request, reservation string, risk domain.Micros) Request {
	digest := sha256.Sum256(fmt.Appendf(nil, "dsp-pair-bid/v1/%s/%d", reservation, risk))
	copy(r.Bid.Bid[:], digest[:16])
	return r
}

func prepare(ctx context.Context, db *sql.DB, base Request, risk domain.Micros) (Request, error) {
	return (&coordinator{db: db}).prepareLine(ctx, base, risk)
}

func (c *coordinator) prepareLine(ctx context.Context, base Request, risk domain.Micros) (Request, error) {
	id := "res-" + rand.Text()
	r := withBudgetID(base, id, risk)
	p, e := Build(r)
	if e != nil || !validClock(time.Now(), p) || !time.Now().Before(r.Earliest) || risk <= 0 || len(c.demands(r, risk)) == 0 {
		return Request{}, ErrPlan
	}
	hold := receiptID(r, p)
	if c.dedicatedLine != (ID{}) && !c.matchesCampaign(ctx, r) {
		return Request{}, ErrPlan
	}
	_, e = c.db.ExecContext(ctx, "INSERT INTO fc_prepared(line_id,tenant,opportunity,reservation,hold_digest,risk) VALUES(UNHEX(?),?,?,?,?,?)", c.demands(r, risk)[0].ScopeID[:32], r.Tenant[:], r.Opportunity[:], id, hold[:], risk)
	if e != nil {
		return Request{}, e
	}
	return r, nil
}

func (c *coordinator) matchesCampaign(ctx context.Context, r Request) bool {
	var one int
	return c.tenant == r.Tenant && c.db.QueryRowContext(ctx, `SELECT 1 FROM line_item l JOIN campaign a USING(tenant_id,campaign_id)
 WHERE l.tenant_id=? AND l.line_item_id=? AND a.advertiser_id=? AND a.campaign_id=?
 AND l.status='active' AND a.status='active'`, r.Tenant[:], c.dedicatedLine[:], r.Limits[0].Resource[:], r.Limits[1].Resource[:]).Scan(&one) == nil
}

func preparedID(ctx context.Context, db *sql.DB, r Request, risk domain.Micros) (string, error) {
	var id string
	err := db.QueryRowContext(ctx, "SELECT reservation FROM fc_prepared WHERE tenant=? AND opportunity=? AND risk=?", r.Tenant[:], r.Opportunity[:], risk).Scan(&id)
	return id, err
}

// Check the immutable registration and received bytes BEFORE reserving
// budget. The locked permit consumption still arbitrates concurrent close.
func (c *coordinator) enterPrepared(ctx context.Context, r Request, v permit, risk domain.Micros) admissionStep {
	k, ok := c.key(r, risk)
	if !ok || !time.Now().Before(r.Earliest) || v.ticket == ([32]byte{}) || v.binding == ([32]byte{}) {
		return observeOnly
	}
	id, e := preparedID(ctx, c.db, r, risk)
	if e != nil || withBudgetID(r, id, risk).Bid != r.Bid {
		return observeOnly
	}
	if c.dedicatedLine != (ID{}) && !c.matchesCampaign(ctx, r) {
		return observeOnly
	}
	k.reservation = id
	digest := v.digest(r.Subject)
	if !changed(c.db.ExecContext(ctx, `INSERT INTO fc_attempt
(tenant,opportunity,auction,imp,bid,reservation,hold_digest,ticket,risk)
SELECT p.tenant,p.opportunity,?,?,?,p.reservation,p.hold_digest,?,p.risk
FROM fc_prepared p JOIN frequency_inbox i ON i.tenant=LOWER(HEX(p.tenant))
 AND i.hold_digest=p.hold_digest AND i.ticket=LOWER(HEX(?)) AND i.digest=?
WHERE p.line_id=UNHEX(?) AND p.tenant=? AND p.opportunity=? AND p.reservation=? AND p.hold_digest=? AND p.risk=?
 AND i.received=1 AND i.closed=0 AND i.consumed=0
 AND i.until_us>UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6))*1000000`,
		r.Auction[:], r.Imp[:], r.Bid.Bid[:], v.ticket[:], v.ticket[:], digest[:], c.demands(r, risk)[0].ScopeID[:32], r.Tenant[:], r.Opportunity[:], id, k.hold[:], risk)) {
		return observeOnly
	}
	return c.enterClaimed(ctx, r, v, risk, k)
}

// Observation of past success is never a fresh admission, even if still held.
func (c *coordinator) observed(ctx context.Context, r Request, v permit, risk domain.Micros) bool {
	k, ok := c.key(r, risk)
	if !ok {
		return false
	}
	var raw []byte
	digest := v.digest(r.Subject)
	err := c.db.QueryRowContext(ctx, `SELECT a.reservation,a.receipt FROM fc_attempt a
 JOIN fc_prepared p USING(tenant,opportunity,reservation,hold_digest,risk)
 JOIN fc_hold h ON h.tenant=a.tenant AND h.opportunity=a.opportunity AND h.receipt=a.hold_digest
 JOIN frequency_inbox i ON i.tenant=LOWER(HEX(a.tenant)) AND i.ticket=LOWER(HEX(a.ticket)) AND i.hold_digest=a.hold_digest
 WHERE a.tenant=? AND a.opportunity=? AND a.hold_digest=? AND a.risk=? AND a.ticket=? AND a.phase='ready'
 AND i.digest=? AND i.received=1 AND i.consumed=1`, r.Tenant[:], r.Opportunity[:], k.hold[:], risk, v.ticket[:], digest[:]).Scan(&k.reservation, &raw)
	return err == nil && len(raw) == 32 && withBudgetID(r, k.reservation, risk).Bid == r.Bid && c.exact(ctx, k, c.demands(r, risk), [32]byte(raw))
}
