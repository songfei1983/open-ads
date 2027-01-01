//go:build frequencylive

package ledger

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type FrequencyRecorder struct {
	Gate     *Gate
	Accepted time.Time
}

var errAcceptance = errors.New("frequency acceptance mismatch")

func (f FrequencyRecorder) RecordImpression(ctx context.Context, imp Impression) (ImpressionResult, error) {
	g := f.Gate
	if g == nil || g.closed.Valid || imp.EventType != "" || imp.BURLTarget == "" {
		return ImpressionResult{}, errAcceptance
	}
	o := g.scope
	key := SourceEventKey(g.store.tenantID, imp.AuctionID, imp.BidID, imp.ImpID, EventTypeImpression, 1)
	if key != o.Source || f.Accepted.Year() < 1970 || f.Accepted.UnixNano() < g.issued || !f.Accepted.Before(o.Deadline) {
		return ImpressionResult{}, errAcceptance
	}
	fact, err := g.fact(ctx)
	if err != nil {
		return ImpressionResult{}, err
	}
	if fact.EventID != "" {
		return ImpressionResult{EventID: fact.EventID, Status: "duplicate"}, nil
	}
	_, err = g.tx.ExecContext(ctx, "UPDATE fc_gate SET writer=CONNECTION_ID() WHERE tenant_id=? AND opportunity=?", g.store.tenant, o.ID[:])
	if err != nil {
		return ImpressionResult{}, err
	}
	return g.store.recordImpression(ctx, imp, g.tx, func(ctx context.Context, tx *sql.Tx, event []byte) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO fc_acceptance
(tenant_id,event_id,opportunity,hold_ref,gen,policy_ver,auction_id,imp_id,bid_id,binding,accepted_ns,deadline_ns)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, g.store.tenant, event, o.ID[:], o.Hold[:], o.Generation, o.Policy,
			imp.AuctionID, imp.ImpID, imp.BidID, o.Binding[:], f.Accepted.UnixNano(), o.Deadline.UnixNano())
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, "UPDATE fc_gate SET writer=NULL WHERE tenant_id=? AND opportunity=?", g.store.tenant, o.ID[:])
		return e
	})
}
