//go:build consentlive && frequencylive

package consent

import (
	"context"
	"database/sql"
	"errors"

	"github.com/songfei1983/open-ads/identity"
)

// No network calls under the withdrawal lock. A lost SQL response can be
// resolved by repeating the monotone close, never by resending a disclosure.
func (a *Synthetic) recordClose(ctx context.Context, s identity.ConsentScope) (result error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return ErrPending
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			result = ErrPending
		}
	}()
	var epoch uint64
	if err = tx.QueryRowContext(ctx, `SELECT deny_epoch FROM synthetic_consent
 WHERE tenant=? AND subject_ref=? AND denied=1 AND deny_requested=1 FOR UPDATE`, a.authority.tenant, s.SubjectRef).Scan(&epoch); err != nil || epoch != s.DenyEpoch+1 || s.Tenant != a.authority.tenant {
		return ErrPending
	}
	args := []any{s.Tenant, s.SubjectRef, epoch, ticket(s), s.NormalizedDigest}
	var multi bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM synthetic_frequency_drain
 WHERE tenant=? AND subject_ref=? AND deny_epoch=? AND scope_ticket=?)`, args[:4]...).Scan(&multi)
	if err != nil {
		return ErrPending
	}
	// Single-ticket completion still requires terminal handoff.
	if !multi {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_frequency_ack(tenant,subject_ref,deny_epoch,scope_ticket,body_digest)
 SELECT d.tenant,d.subject_ref,d.deny_epoch,d.scope_ticket,g.body_digest
 FROM synthetic_frequency_drain d JOIN synthetic_frequency_grant g USING(tenant,subject_ref,opportunity,scope_ticket)
 LEFT JOIN synthetic_frequency_ack a ON a.tenant=d.tenant AND a.subject_ref=d.subject_ref
 AND a.deny_epoch=d.deny_epoch AND a.scope_ticket=d.scope_ticket
 WHERE d.tenant=? AND d.subject_ref=? AND d.deny_epoch=? AND d.scope_ticket=?
 AND g.deny_epoch+1=d.deny_epoch AND g.body_digest=UNHEX(?) AND a.scope_ticket IS NULL`, args...)
	if err != nil {
		return ErrPending
	}
	var one int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM synthetic_frequency_ack WHERE tenant=? AND subject_ref=? AND deny_epoch=?
 AND scope_ticket=? AND body_digest=UNHEX(?)`, args...).Scan(&one)
	if err != nil || tx.Commit() != nil {
		return ErrPending
	}
	return nil
}
