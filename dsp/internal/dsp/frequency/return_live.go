//go:build frequencylive && budgetpair

package frequency

import (
	"context"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
)

// Single synthetic risk profile. Lookup never grants another dispatch.
func (c *coordinator) returnRisk(ctx context.Context, r Request, v permit, lookup bool) bool {
	return c.checkReturn(ctx, r, v, lookup, false)
}
func (c *coordinator) reconcile(ctx context.Context, r Request, v permit) bool {
	return c.checkReturn(ctx, r, v, true, true)
}
func (c *coordinator) checkReturn(ctx context.Context, r Request, v permit, lookup, checkpoint bool) bool {
	k, ok := c.key(r, 7)
	if !ok {
		return false
	}
	id, e := preparedID(ctx, c.db, r, 7)
	if e != nil || withBudgetID(r, id, 7).Bid != r.Bid {
		return false
	}
	k.reservation = id
	want := c.demands(r, 7)
	res := lease.Reservation{ID: id, Demands: want, LeaseIDs: map[string]string{}}
	for _, d := range want {
		res.LeaseIDs[d.ScopeID] = lease.SyntheticLeaseID(id, d.ScopeID)
	}
	receipt := receiptHash(k, res, want)
	seal := sealID(k, receipt, v.ticket)
	cfg := configHash(r)
	digest := v.digest(r.Subject)
	return c.reader.ReturnSynthetic(ctx, c.db, res, lease.ReturnFence{
		Subject: r.Subject, Config: cfg, Generation: r.Generation, Policy: r.PolicyVersion,
		Opportunity: r.Opportunity, Auction: r.Auction, Imp: r.Imp, Bid: r.Bid.Bid,
		Hold: k.hold, Ticket: v.ticket, Digest: digest, Receipt: receipt, Seal: seal,
	}, lookup, checkpoint)
}
