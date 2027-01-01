//go:build consentlive

package consent

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/songfei1983/open-ads/identity"
	"time"
)

// ProvisionDisclosure is a separate trusted action before any handoff.
// The lookup row owns the common withdrawal epoch, never the DSP permission.
func (a *Synthetic) ProvisionDisclosure(ctx context.Context, lookup, d identity.ConsentScope, end time.Time) error {
	want := lookup
	want.Purpose, want.Recipient = "audience_disclosure", "dsp-a"
	want.PolicyVersion, want.ConsentRevision = d.PolicyVersion, d.ConsentRevision
	if d != want || d.Tenant != a.authority.tenant || lookup.Purpose != "audience_lookup" || lookup.Recipient != "ssp-a" || d.PolicyVersion == 0 || d.ConsentRevision == 0 || !end.After(a.authority.now()) {
		return ErrDenied
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	parent, err := json.Marshal(lookup)
	if err != nil {
		return err
	}
	res, err := a.db.ExecContext(ctx, `UPDATE synthetic_consent SET disclosure_bytes=?,disclosure_until=?,lookup_ticket=?
 WHERE tenant=? AND subject_ref=? AND deny_requested=0 AND denied=0 AND scope_bytes=? AND disclosure_bytes IS NULL
 AND expires_at>UTC_TIMESTAMP(6) AND NOT EXISTS (SELECT 1 FROM synthetic_handoff WHERE tenant=? AND subject_ref=?)`, raw, end.UTC(), ticket(lookup), d.Tenant, d.SubjectRef, parent, d.Tenant, d.SubjectRef)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return ErrDenied
	}
	return nil
}

// Both admission and dispatch lock the same subject as withdrawal. A matched
// lookup is necessary in addition to the exact independently provisioned grant.
func grantEnd(ctx context.Context, tx *sql.Tx, s identity.ConsentScope, exclusive bool) (time.Time, error) {
	if s.Purpose == "frequency" {
		return frequencyEnd(ctx, tx, s, exclusive)
	}
	data, err := json.Marshal(s)
	if err != nil {
		return time.Time{}, err
	}
	query := `SELECT expires_at FROM synthetic_consent WHERE tenant=? AND subject_ref=? AND deny_epoch=? AND deny_requested=0 AND denied=0 AND scope_bytes=? AND expires_at>UTC_TIMESTAMP(6)`
	if s.Purpose == "export" {
		query = `SELECT export_until FROM synthetic_consent WHERE tenant=? AND subject_ref=? AND deny_epoch=? AND deny_requested=0 AND denied=0 AND export_bytes=? AND export_until>UTC_TIMESTAMP(6)`
	}
	if s.Purpose == "measurement" {
		query = `SELECT measurement_until FROM synthetic_consent WHERE tenant=? AND subject_ref=? AND deny_epoch=? AND deny_requested=0 AND denied=0 AND measurement_bytes=? AND measurement_until>UTC_TIMESTAMP(6)`
	}
	if s.Purpose == "audience_disclosure" {
		query = `SELECT LEAST(c.expires_at,c.disclosure_until,h.deadline) FROM synthetic_consent c
 JOIN synthetic_handoff h ON h.tenant=c.tenant AND h.subject_ref=c.subject_ref AND h.ticket=c.lookup_ticket
 WHERE c.tenant=? AND c.subject_ref=? AND c.deny_epoch=? AND c.deny_requested=0 AND c.denied=0 AND c.disclosure_bytes=?
 AND h.state='matched' AND h.deadline>UTC_TIMESTAMP(6) AND c.expires_at>UTC_TIMESTAMP(6) AND c.disclosure_until>UTC_TIMESTAMP(6)`
	}
	if exclusive {
		query += " FOR UPDATE"
	} else {
		query += " LOCK IN SHARE MODE"
	}
	var end time.Time
	err = tx.QueryRowContext(ctx, query, s.Tenant, s.SubjectRef, s.DenyEpoch, data).Scan(&end)
	return end, err
}
