//go:build consentlive && frequencylive

package consent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

const maxFrequencyGrants = 20

// The parent pins the seat, policy, revision and epoch. Its first deadline
// caps every child. It lacks a binding and can never be signed itself.
func frequencyParent(s identity.ConsentScope) ([]byte, error) {
	s.RequestBinding = ""
	s.NormalizedDigest = ""
	return json.Marshal(s)
}

func (a *Synthetic) registerOpportunity(ctx context.Context, s identity.ConsentScope, f Frequency) (result error) {
	now := a.authority.now().UTC()
	probe := identity.ConsentDecision{SchemaVersion: 1, ConsentScope: s, Issuer: "dmp", Decision: "allow", IssuedAt: now, ExpiresAt: now.Add(time.Second)}
	if !f.Until.After(now) || !validSubject(s.SubjectRef) || probe.SigningInput() == nil {
		return ErrDenied
	}
	parent, err := frequencyParent(s)
	if err != nil {
		return err
	}
	data := ticket(s)
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			result = errors.Join(result, e)
		}
	}()
	// The no-op duplicate update takes the same exclusive lock as BeginDeny.
	_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_consent(tenant,subject_ref,deny_epoch,scope_bytes,expires_at)
 VALUES(?,?,?,?,?) ON DUPLICATE KEY UPDATE tenant=tenant`, s.Tenant, s.SubjectRef, s.DenyEpoch, parent, f.Until.UTC())
	if err != nil {
		return err
	}
	var one int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM synthetic_consent c
 WHERE tenant=? AND subject_ref=? AND deny_epoch=? AND scope_bytes=? AND denied=0 AND deny_requested=0
 AND expires_at>=? AND ?>UTC_TIMESTAMP(6)
 AND (SELECT COUNT(*) FROM synthetic_frequency_grant g WHERE g.tenant=c.tenant AND g.subject_ref=c.subject_ref)<?
 AND NOT EXISTS (SELECT 1 FROM synthetic_handoff h WHERE h.tenant=c.tenant AND h.subject_ref=c.subject_ref)
 FOR UPDATE`, s.Tenant, s.SubjectRef, s.DenyEpoch, parent, f.Until.UTC(), f.Until.UTC(), maxFrequencyGrants).Scan(&one)
	if err != nil {
		return ErrDenied
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_frequency_grant
 (tenant,subject_ref,opportunity,hold_digest,deny_epoch,scope_ticket,body_digest,expires_at) VALUES(?,?,?,?,?,?,UNHEX(?),?)`,
		s.Tenant, s.SubjectRef, f.Opportunity[:], f.Hold[:], s.DenyEpoch, data, s.NormalizedDigest, f.Until.UTC())
	if err != nil {
		return ErrDenied
	}
	return tx.Commit()
}

func frequencyEnd(ctx context.Context, tx *sql.Tx, s identity.ConsentScope, exclusive bool) (time.Time, error) {
	parent, err := frequencyParent(s)
	if err != nil {
		return time.Time{}, err
	}
	data := ticket(s)
	lock := " LOCK IN SHARE MODE"
	if exclusive {
		lock = " FOR UPDATE"
	}
	var end time.Time
	err = tx.QueryRowContext(ctx, `SELECT expires_at FROM synthetic_consent
 WHERE tenant=? AND subject_ref=? AND deny_epoch=? AND scope_bytes=? AND denied=0 AND deny_requested=0 AND expires_at>UTC_TIMESTAMP(6)`+lock,
		s.Tenant, s.SubjectRef, s.DenyEpoch, parent).Scan(&end)
	if err != nil {
		return time.Time{}, ErrDenied
	}
	// Reject oversized historic sets even if previously registered. The parent
	// lock serializes this count with registration and withdrawal.
	query := `SELECT expires_at FROM synthetic_frequency_grant g WHERE tenant=? AND subject_ref=? AND deny_epoch=?
 AND scope_ticket=? AND expires_at<=? AND expires_at>UTC_TIMESTAMP(6)`
	args := []any{s.Tenant, s.SubjectRef, s.DenyEpoch, data, end}
	if exclusive {
		args = append(args, maxFrequencyGrants)
		query += ` AND (SELECT COUNT(*) FROM synthetic_frequency_grant x
 WHERE x.tenant=g.tenant AND x.subject_ref=g.subject_ref)<=?`
	}
	err = tx.QueryRowContext(ctx, query+lock, args...).Scan(&end)
	return end, err
}
