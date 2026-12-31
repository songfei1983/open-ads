//go:build frequencylive

package ledger

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// FrequencyRecorder carries verified service facts for one SDK call only.
type FrequencyRecorder struct {
	Store              *Store
	Tenant             string
	Opportunity        [16]byte
	Hold, Binding      [32]byte
	Generation, Policy uint64
	Accepted, Deadline time.Time
}

var errAcceptance = errors.New("frequency acceptance mismatch")

func (f FrequencyRecorder) valid() bool {
	return f.Store != nil && f.Tenant == f.Store.tenantID && f.Opportunity != ([16]byte{}) &&
		f.Hold != ([32]byte{}) && f.Binding != ([32]byte{}) && f.Generation > 0 && f.Policy > 0 &&
		f.Accepted.Year() >= 1970 && f.Deadline.Year() <= 2261 && f.Accepted.Before(f.Deadline)
}

func (f FrequencyRecorder) RecordImpression(ctx context.Context, imp Impression) (ImpressionResult, error) {
	if !f.valid() || imp.AuctionID == "" || imp.ImpID == "" || imp.BidID == "" || imp.BURLTarget == "" || imp.EventType != "" {
		return ImpressionResult{}, errAcceptance
	}
	key := SourceEventKey(f.Store.tenantID, imp.AuctionID, imp.BidID, imp.ImpID, EventTypeImpression, 1)
	result, err := f.Store.duplicateImpression(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		result, err = f.Store.recordImpression(ctx, imp, func(ctx context.Context, tx *sql.Tx, event []byte) error {
			_, e := tx.ExecContext(ctx, `INSERT INTO fc_acceptance
(tenant_id,event_id,opportunity,hold_ref,gen,policy_ver,auction_id,imp_id,bid_id,binding,accepted_ns,deadline_ns)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, f.Store.tenant, event, f.Opportunity[:], f.Hold[:], f.Generation, f.Policy,
				imp.AuctionID, imp.ImpID, imp.BidID, f.Binding[:], f.Accepted.UnixNano(), f.Deadline.UnixNano())
			return e
		})
	}
	if err != nil || result.Status != "duplicate" {
		return result, err
	}
	// A legacy duplicate without the original proof must never create one.
	var first int64
	err = f.Store.db.QueryRowContext(ctx, `SELECT accepted_ns FROM fc_acceptance
WHERE tenant_id=? AND event_id=UNHEX(?) AND opportunity=? AND hold_ref=? AND gen=? AND policy_ver=?
AND auction_id=? AND imp_id=? AND bid_id=? AND binding=? AND deadline_ns=?`,
		f.Store.tenant, result.EventID, f.Opportunity[:], f.Hold[:], f.Generation, f.Policy, imp.AuctionID, imp.ImpID, imp.BidID, f.Binding[:], f.Deadline.UnixNano()).Scan(&first)
	if err != nil || first >= f.Deadline.UnixNano() {
		return ImpressionResult{}, errAcceptance
	}
	return result, nil
}
