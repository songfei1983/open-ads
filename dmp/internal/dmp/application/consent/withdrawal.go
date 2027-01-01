//go:build consentlive

package consent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/songfei1983/open-ads/identity"
)

// commitWithdrawal serializes with grant creation and live admission. A
// committed retry only repairs Valkey and never changes a completed task.
func (a *Synthetic) commitWithdrawal(ctx context.Context, subject string) (result error) {
	tenant := a.authority.tenant
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			result = errors.Join(result, e)
		}
	}()
	var denied bool
	var epoch uint64
	var data, digest, order, paired []byte
	err = tx.QueryRowContext(ctx, `SELECT denied,deny_epoch,measurement_bytes,measurement_scope,scope_bytes,paired_ticket
 FROM synthetic_consent WHERE tenant=? AND subject_ref=? AND deny_requested=1 FOR UPDATE`, tenant, subject).Scan(&denied, &epoch, &data, &digest, &order, &paired)
	if err != nil {
		return err
	}
	if denied {
		return tx.Commit()
	}
	if !validTarget(tenant, subject, epoch, data, digest) {
		return ErrDenied
	}
	phase, err := lockPairedHandoff(ctx, tx, tenant, subject, data, paired)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE synthetic_consent SET denied=1,deny_epoch=deny_epoch+1,
 paired_ticket=NULL,scope_bytes=NULL,expires_at=NULL,measurement_bytes=NULL,measurement_scope=NULL,measurement_until=NULL,
 export_bytes=NULL,export_until=NULL,disclosure_bytes=NULL,disclosure_until=NULL,lookup_ticket=NULL WHERE tenant=? AND subject_ref=?`, tenant, subject)
	if err != nil {
		return err
	}
	if err := freezeFrequency(ctx, tx, tenant, subject, epoch); err != nil {
		return err
	}
	if err := queueOrder(ctx, tx, tenant, subject, epoch, order); err != nil {
		return err
	}
	if data != nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_withdrawal_task(tenant,subject_ref,scope_digest,deny_epoch,action,paired_ticket,paired_state)
 VALUES(?,?,?,?,'erase_metrics',?,?)`, tenant, subject, digest, epoch+1, paired, phase)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func validTarget(tenant, subject string, epoch uint64, data, digest []byte) bool {
	if data == nil && digest == nil {
		return true
	}
	var s identity.ConsentScope
	if json.Unmarshal(data, &s) != nil || s.Tenant != tenant || s.SubjectRef != subject || s.DenyEpoch != epoch || s.Purpose != "measurement" {
		return false
	}
	return len(digest) == 64 && string(digest) == metricScope(tenant, s.Recipient, metricSink, s.RequestBinding)
}

func queueOrder(ctx context.Context, tx *sql.Tx, tenant, subject string, epoch uint64, order []byte) error {
	var s identity.ConsentScope
	if order != nil && json.Unmarshal(order, &s) != nil {
		return ErrDenied
	}
	if s.Purpose == "attribution" && s.KeyID == "report-v1" {
		scope := orderScope(s)
		if scope == "" || s.Tenant != tenant || s.SubjectRef != subject || s.DenyEpoch != epoch {
			return ErrDenied
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO synthetic_withdrawal_task(tenant,subject_ref,scope_digest,deny_epoch,action)
 VALUES(?,?,?,?,'unlink_order')`, tenant, subject, scope, epoch+1); err != nil {
			return err
		}
	}
	return nil
}

// The consent row is already locked, preventing new handoffs. Keep the
// exact ticket even if a sending handoff cannot yet be confirmed.
func lockPairedHandoff(ctx context.Context, tx *sql.Tx, tenant, subject string, data, paired []byte) (any, error) {
	if paired == nil {
		return nil, nil
	}
	var grant identity.ConsentScope
	if json.Unmarshal(data, &grant) != nil || !bytes.Equal(ticket(grant), paired) {
		return nil, ErrDenied
	}
	var state string
	err := tx.QueryRowContext(ctx, "SELECT state FROM synthetic_handoff WHERE tenant=? AND subject_ref=? AND ticket=? FOR UPDATE", tenant, subject, paired).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return "absent", nil
	}
	return state, err
}
