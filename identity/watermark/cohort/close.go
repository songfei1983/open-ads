//go:build projectionlive && financeprojection

package cohort

import (
	"context"
	"database/sql"
	"errors"

	"github.com/songfei1983/open-ads/identity/watermark"
)

// Close is invoked separately at each synthetic source. The click reference
// stays within source validation and is never included in returned metadata.
func (m Manifest) Close(ctx context.Context, db *sql.DB, v watermark.SealBinding, click [16]byte) (result error) {
	pin := m.Pin(3, v.Revision)
	if v.Source == "ssp" {
		pin = m.Pin(v.Revision, 2)
	}
	if db == nil || !m.accepts(pin) || (v != pin.Supply && v != pin.Demand) || click == [16]byte{} {
		return errOpen
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			result = errors.Join(result, e)
		}
	}()
	key := m.Binding()
	var ok int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM synthetic_stream WHERE tenant_id=? AND revision=? AND tail=? AND UTC_TIMESTAMP(6)>=?
 AND (sealed_revision IS NULL OR (sealed_scope=? AND sealed_source=? AND sealed_start=? AND sealed_end=?)) FOR UPDATE`, m.Tenant[:], v.Revision, v.Tail, v.End, key[:], v.Source, v.Start, v.End).Scan(&ok)
	if err != nil {
		return err
	}
	if !m.complete(ctx, tx, v, click) {
		return errOpen
	}
	_, err = tx.ExecContext(ctx, `UPDATE synthetic_stream SET sealed_start=?,sealed_end=?,sealed_tail=tail,sealed_revision=revision,sealed_scope=?,sealed_source=? WHERE tenant_id=?`, v.Start, v.End, key[:], v.Source, m.Tenant[:])
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (m Manifest) complete(ctx context.Context, tx *sql.Tx, v watermark.SealBinding, click [16]byte) bool {
	if v.Source == "ssp" {
		return watermark.ConfirmedSSP(ctx, tx, v) && m.inventory(ctx, tx, v, click)
	}
	return watermark.ConfirmedDSP(ctx, tx, v) && m.orders(ctx, tx, v, click)
}

// Exactly two paid impressions and one order-matched click. A subsequent
// click on the other impression is a late arrival at the pinned clock in
// the weekly fixture. In the wall-clock fixture it must be outside the cut.
func (m Manifest) inventory(ctx context.Context, tx *sql.Tx, v watermark.SealBinding, click [16]byte) bool {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*)=2 AND COUNT(c.click_ref)=?
 AND COUNT(CASE WHEN c.clicked_at>=i.occurred_at AND c.clicked_at<? AND c.clicked_at=? AND c.click_ref=? THEN 1 END)=1
 AND COUNT(CASE WHEN ((?=0 AND c.clicked_at>=?) OR (?<>0 AND c.clicked_at=? AND c.click_ref<>?)) THEN 1 END)=?
 FROM ssp_delivery_event i LEFT JOIN ssp_click c ON c.tenant_id=i.tenant_id AND c.impression_key=i.source_event_key
 WHERE i.tenant_id=? AND i.publisher_id=? AND i.placement_id=? AND i.dsp_id=? AND i.creative_id=?
 AND i.event_type='impression' AND i.occurred_at>=? AND i.occurred_at<? AND i.schema_version=1
 AND (?=0 OR i.occurred_at=?) AND i.currency='USD' AND i.amount_micros=1000`, v.Revision-2, v.End, m.Click, click[:], int64(m.Observation), v.End, int64(m.Observation), m.Click, click[:], v.Revision-3, m.Tenant[:], m.Publisher[:], m.Placement[:], m.Seat[:], m.Creative[:], v.Start, v.End, int64(m.Observation), v.Start).Scan(&ok)
	return err == nil && ok
}

func (m Manifest) orders(ctx context.Context, tx *sql.Tx, v watermark.SealBinding, click [16]byte) bool {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*)=? AND
 (SELECT COUNT(*) FROM advertiser_spend_ledger l JOIN dsp_delivery_event e ON l.tenant_id=e.tenant_id AND l.source_event_id=e.event_id
 WHERE l.tenant_id=? AND l.advertiser_id=? AND l.campaign_id=? AND e.line_item_id=? AND l.currency='USD' AND l.amount_micros=1000 AND l.entry_type='billable')=2
 FROM dsp_conversion WHERE tenant_id=? AND advertiser_id=? AND order_key=UNHEX(REPEAT('b',64)) AND click_ref=?
 AND purchased_at=? AND purchased_at>=? AND purchased_at<? AND gross_micros=6000 AND currency='USD'
 AND (?=0 OR (received_at=TIMESTAMPADD(SECOND,2,?) AND received_at<?))
 AND event_version BETWEEN 1 AND ? AND refunded_micros=IF(event_version=1,0,1000)`, v.Revision, m.Tenant[:], m.Advertiser[:], m.Campaign[:], m.Line[:], m.Tenant[:], m.Advertiser[:], click[:], m.Click, v.Start, v.End, int64(m.Observation), v.Start, v.End, v.Revision).Scan(&ok)
	return err == nil && ok
}
