//go:build consentlive && reportlive

package consent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/songfei1983/open-ads/identity"
)

// No data recipient is registered. This scope can only preflight consent.
func exportRequest(m identity.ConsentScope) identity.ConsentScope {
	m.Purpose, m.Recipient = "export", "local-export-preflight"
	m.RequestBinding = "export/v1/" + m.RequestBinding
	m.NormalizedDigest = fmt.Sprintf("%x", sha256.Sum256([]byte("export/preflight/v1\x00"+m.NormalizedDigest)))
	return m
}

// Trusted DMP provisioning only. The measurement grant pins the resource,
// never the permission. A retry cannot refresh the separate short lease.
func (a *Synthetic) grantExport(ctx context.Context, m identity.ConsentScope) error {
	if m.Tenant != a.authority.tenant || m.KeyID != a.authority.keyID || m.Provider != "synthetic" || m.Region != "test" || m.Purpose != "measurement" || metricScope(m.Tenant, m.Recipient, metricSink, m.RequestBinding) == "" {
		return ErrDenied
	}
	parent, err := json.Marshal(m)
	if err != nil {
		return err
	}
	data, err := json.Marshal(exportRequest(m))
	if err != nil {
		return err
	}
	r, err := a.db.ExecContext(ctx, `UPDATE synthetic_consent SET export_bytes=?,export_until=LEAST(measurement_until,UTC_TIMESTAMP(6)+INTERVAL 10 SECOND)
 WHERE tenant=? AND subject_ref=? AND deny_epoch=? AND deny_requested=0 AND denied=0 AND measurement_bytes=? AND measurement_until>UTC_TIMESTAMP(6) AND export_bytes IS NULL`, data, m.Tenant, m.SubjectRef, m.DenyEpoch, parent)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil || n != 1 {
		return ErrDenied
	}
	return nil
}
