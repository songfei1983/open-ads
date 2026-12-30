//go:build projectionlive && financeprojection

package conversion

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/songfei1983/open-ads/identity/watermark"
)

// Only the isolated source runner may close this single synthetic purchase
// cohort. The authoritative manifest is fixed independently of observed times.
// A later refund can revise the cohort even when received outside this day.
type orderAuthority struct {
	db     *sql.DB
	tenant string
}

var errOpenDay = errors.New("DSP purchase day not sealed")

func (a orderAuthority) closeDay(ctx context.Context, expected watermark.SealBinding) error {
	return a.checkDay(ctx, expected, true)
}

func (a orderAuthority) current(ctx context.Context, expected watermark.SealBinding) bool {
	return a.checkDay(ctx, expected, false) == nil
}

func (a orderAuthority) checkDay(ctx context.Context, v watermark.SealBinding, closeDay bool) (result error) {
	if !a.accepts(v) {
		return errOpenDay
	}
	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			result = errors.Join(result, e)
		}
	}()
	// Same lock as synthetic_emit and the snapshot invalidation trigger.
	var revision, tail uint64
	var sealed bool
	err = tx.QueryRowContext(ctx, `SELECT revision,tail,COALESCE(sealed_start=? AND sealed_end=? AND sealed_revision=revision AND sealed_tail=tail,0)
 FROM synthetic_stream WHERE tenant_id=UNHEX(?) FOR UPDATE`, v.Start, v.End, a.tenant).Scan(&revision, &tail, &sealed)
	if err != nil {
		return err
	}
	if revision != v.Revision || tail != v.Tail || (!sealed && !closeDay) || !watermark.ConfirmedDSP(ctx, tx, v) {
		return errOpenDay
	}
	if !sealed {
		if err := verifyManifest(ctx, tx, v); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE synthetic_stream SET sealed_start=?,sealed_end=?,sealed_revision=revision,sealed_tail=tail WHERE tenant_id=UNHEX(?)`, v.Start, v.End, a.tenant)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Require every exact signed snapshot in the independently prescribed batch.
// There is no closure for arbitrary dates, inferred versions, or missing rows.
func verifyManifest(ctx context.Context, tx *sql.Tx, v watermark.SealBinding) error {
	validBatch := v.Revision == 2 && v.Tail == 2 || v.Revision == 4 && v.Tail == 3
	if !validBatch {
		return errOpenDay
	}
	var count, matched uint64
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(CASE WHEN advertiser_id=UNHEX(REPEAT('a',32)) AND order_key=UNHEX(REPEAT('c',64))
 AND purchased_at>=? AND purchased_at<? AND currency='USD' AND gross_micros=6000
 AND event_version<=? AND refunded_micros=CASE event_version WHEN 1 THEN 0 WHEN 2 THEN 400 WHEN 3 THEN 800 WHEN 4 THEN 1000 END
 THEN 1 END) FROM dsp_conversion WHERE tenant_id=UNHEX(?)`, v.Start, v.End, v.Revision, v.Tenant).Scan(&count, &matched)
	if err != nil {
		return err
	}
	if count != v.Revision || matched != count {
		return errOpenDay
	}
	return nil
}

func (a orderAuthority) accepts(v watermark.SealBinding) bool {
	start := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	return v.Matches(watermark.SealBinding{Tenant: a.tenant, Source: "dsp", Start: start, End: start.Add(24 * time.Hour), Tail: v.Tail, Revision: v.Revision})
}
