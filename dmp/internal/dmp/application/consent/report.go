//go:build consentlive && reportlive

package consent

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"github.com/songfei1983/open-ads/identity"
	"time"
)

// One exact, immutable order batch per dedicated synthetic subject.
func (a *Synthetic) GrantReport(ctx context.Context, s identity.ConsentScope) error {
	if s.Purpose != "attribution" || s.Recipient != "dsp-report" || s.Provider != "synthetic" || s.Region != "test" {
		return ErrDenied
	}
	return a.provision(ctx, s, a.authority.now().Add(time.Minute))
}

func (a *Synthetic) PrepareReport(ctx context.Context, s identity.ConsentScope, send func() error) (func(context.Context) error, error) {
	order := s.Purpose == "attribution" && s.Recipient == "dsp-report"
	metric := s.Purpose == "measurement" && s.Recipient == "local-analytics"
	if (!order && !metric) || send == nil {
		return nil, ErrDenied
	}
	d, sig, err := a.Issue(ctx, s)
	if err != nil {
		return nil, ErrDenied
	}
	u, err := a.Admit(ctx, s, d, sig)
	if err != nil {
		return nil, ErrDenied
	}
	return func(ctx context.Context) error {
		if err := a.Finalize(ctx, u); err != nil {
			return err
		}
		if err := a.transition(ctx, u, true); err != nil {
			return err
		}
		if send() != nil {
			return ErrPending
		}
		return a.finish(ctx, s, "sending", "delivered")
	}, nil
}

// GrantMeasurement shares the subject's withdrawal row, never its order ticket.
func (a *Synthetic) GrantMeasurement(ctx context.Context, s identity.ConsentScope) error {
	return a.grantMeasurement(ctx, s, nil)
}

// GrantPairedMeasurement fixes the expected ticket before any handoff exists.
func (a *Synthetic) GrantPairedMeasurement(ctx context.Context, s identity.ConsentScope) error {
	id := ticket(s)
	k := TaskKey{s.Tenant, s.SubjectRef, metricScope(s.Tenant, s.Recipient, metricSink, s.RequestBinding), s.DenyEpoch + 1, EraseMetrics}
	if !matchesPairedTarget(k, s, id, pairedHash(id)) {
		return ErrDenied
	}
	return a.grantMeasurement(ctx, s, id)
}

func (a *Synthetic) grantMeasurement(ctx context.Context, s identity.ConsentScope, paired []byte) error {
	if s.Purpose != "measurement" || s.Recipient != "local-analytics" || s.Provider != "synthetic" || s.Region != "test" || s.Tenant != a.authority.tenant || s.KeyID != a.authority.keyID {
		return ErrDenied
	}
	digest := metricScope(s.Tenant, s.Recipient, metricSink, s.RequestBinding)
	if digest == "" {
		return ErrDenied
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	r, err := a.db.ExecContext(ctx, `UPDATE synthetic_consent SET paired_ticket=?,measurement_bytes=?,measurement_scope=?,measurement_until=UTC_TIMESTAMP(6)+INTERVAL 30 SECOND
 WHERE tenant=? AND subject_ref=? AND deny_epoch=? AND deny_requested=0 AND denied=0 AND measurement_bytes IS NULL`, paired, data, digest, s.Tenant, s.SubjectRef, s.DenyEpoch)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil || n != 1 {
		return ErrDenied
	}
	return nil
}

func (a *Synthetic) Unlink(ctx context.Context, s identity.ConsentScope, key ed25519.PublicKey, exchange func(context.Context, string, string, bool) ([]byte, error)) error {
	scope := orderScope(s)
	if scope == "" || s.Tenant != a.authority.tenant {
		return ErrDenied
	}
	q := eraseQueue{a, s.SubjectRef, scope, key, exchange, false}
	return q.stepAction(ctx, UnlinkOrder)
}

func OrderTarget(s identity.ConsentScope) string {
	return eraseID(TaskKey{s.Tenant, s.SubjectRef, orderScope(s), s.DenyEpoch + 1, UnlinkOrder})
}

// MeasurementReceipt exposes only a GET closure for the pinned test receiver.
// Recovery proves a prior send, never a new grant or a fresh dispatch.
func (a *Synthetic) MeasurementReceipt(s identity.ConsentScope, port int, server *x509.Certificate, client tls.Certificate) (string, func(context.Context) error, error) {
	if s.Purpose != "measurement" || s.Recipient != "local-analytics" || s.Tenant != a.authority.tenant || s.Provider != "synthetic" || s.Region != "test" || server == nil || port < 1 || port > 65535 || len(client.Certificate) == 0 {
		return "", nil, ErrDenied
	}
	out := a.bind(s.Recipient, port, server, client)
	return fmt.Sprintf("%x", ticket(s)), func(ctx context.Context) error { return out.Reconcile(ctx, s) }, nil
}

// PreparePairedReport rejects a legacy grant even for identical content.
// The immutable marker is installed only by GrantPairedMeasurement.
func (a *Synthetic) PreparePairedReport(ctx context.Context, s identity.ConsentScope, send func() error) (func(context.Context) error, error) {
	var ok int
	err := a.db.QueryRowContext(ctx, `SELECT 1 FROM synthetic_consent WHERE tenant=? AND subject_ref=? AND paired_ticket=? AND deny_epoch=? AND denied=0 AND deny_requested=0`, a.authority.tenant, s.SubjectRef, ticket(s), s.DenyEpoch).Scan(&ok)
	if err != nil {
		return nil, ErrDenied
	}
	return a.PrepareReport(ctx, s, send)
}
