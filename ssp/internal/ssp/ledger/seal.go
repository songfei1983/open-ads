//go:build projectionlive && financeprojection

package ledger

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/songfei1983/open-ads/identity/watermark"
)

var errUnsealed = errors.New("SSP synthetic day not sealed")

// CloseSyntheticDay is a source-side operation for the fixed isolated manifest.
// No date, tenant or revision is inferred from observed maxima.
func (s *Store) CloseSyntheticDay(ctx context.Context, v watermark.SealBinding) error {
	return s.supplySeal(ctx, v, true)
}

func (s *Store) SyntheticDayCurrent(ctx context.Context, v watermark.SealBinding) bool {
	return s.supplySeal(ctx, v, false) == nil
}

func (s *Store) supplySeal(ctx context.Context, v watermark.SealBinding, closeDay bool) error {
	start := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	expected := watermark.SealBinding{Tenant: s.tenantID, Source: "ssp", Start: start, End: start.Add(24 * time.Hour), Revision: v.Revision, Tail: v.Revision}
	if !v.Matches(expected) || v.Revision > 3 {
		return errUnsealed
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer rollback(tx)
	// Both insertion triggers take this row before publishing their revision.
	var closed bool
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(sealed_start=? AND sealed_end=? AND sealed_revision=revision AND sealed_tail=tail,0)
 FROM synthetic_stream WHERE tenant_id=? AND revision=? AND tail=? FOR UPDATE`, v.Start, v.End, s.tenant, v.Revision, v.Tail).Scan(&closed)
	if err != nil {
		return err
	}
	if !watermark.ConfirmedSSP(ctx, tx, v) || (!closed && !closeDay) {
		return errUnsealed
	}
	if !closed {
		if err := s.matchSupply(ctx, tx, v); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE synthetic_stream SET sealed_start=?,sealed_end=?,sealed_revision=revision,sealed_tail=tail WHERE tenant_id=?`, v.Start, v.End, s.tenant)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Exact source facts, independent of payable totals and projection counts.
// Revision 1 is auction-1, 2 adds its click, 3 adds auction-2.
func (s *Store) matchSupply(ctx context.Context, tx *sql.Tx, v watermark.SealBinding) error {
	var impressions, clicks int
	if v.Revision >= 2 {
		clicks = 1
	}
	impressions = int(v.Revision) - clicks
	var total, matched, clicked, allClicks int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*),
 COUNT(DISTINCT CASE WHEN BINARY e.auction_id IN ('auction-1','auction-2') AND (e.auction_id='auction-1' OR ?=2)
 AND BINARY e.bid_id='bid-1' AND BINARY e.imp_id='1' AND e.publisher_id=UNHEX(REPEAT('a',32))
 AND e.occurred_at>=? AND e.occurred_at<? AND BINARY e.currency='USD' AND e.amount_micros=2500 AND e.schema_version=1
 THEN e.auction_id END),
 COUNT(CASE WHEN e.auction_id='auction-1' AND c.clicked_at>=e.occurred_at AND c.clicked_at<? AND c.click_ref=UNHEX(REPEAT('b',32)) THEN 1 END),
 (SELECT COUNT(*) FROM ssp_click WHERE tenant_id=?)
 FROM ssp_delivery_event e LEFT JOIN ssp_click c ON c.tenant_id=e.tenant_id AND c.impression_key=e.source_event_key
 WHERE e.tenant_id=? AND e.event_type='impression'`, impressions, v.Start, v.End, v.End, s.tenant, s.tenant).Scan(&total, &matched, &clicked, &allClicks)
	if err != nil {
		return err
	}
	if total != impressions || matched != impressions || clicked != clicks || allClicks != clicks {
		return errUnsealed
	}
	return nil
}
