//go:build consentlive && reportlive

package consent

import (
	"context"
	"strings"
	"testing"
)

func TestExportPreflight(t *testing.T) {
	ctx := t.Context()
	a, b, m := metricFixture(t, "export-test")
	s := exportRequest(m)
	requireDenied(t, b, s)
	d, sig, err := a.Issue(ctx, m)
	must(t, err)
	if _, err = b.Admit(ctx, s, d, sig); err == nil {
		t.Fatal("measurement reused")
	}
	wrong := m
	wrong.RequestBinding = "metrics/v1/USD/7d/order/" + strings.Repeat("c", 32) + "/" + strings.Repeat("e", 32)
	if a.grantExport(ctx, wrong) == nil {
		t.Fatal("unbound campaign")
	}
	must(t, a.grantExport(ctx, m))
	if b.grantExport(ctx, m) == nil {
		t.Fatal("grant replaced")
	}
	requireDenied(t, b, exportRequest(wrong))
	bad := s
	bad.Recipient = "other"
	requireDenied(t, b, bad)
	bad = s
	bad.Tenant = "other"
	requireDenied(t, b, bad)
	d, sig, err = a.Issue(ctx, s)
	must(t, err)
	u, err := b.Admit(ctx, s, d, sig)
	must(t, err)
	if b.Finalize(ctx, u) == nil {
		t.Fatal("consent alone released export")
	}
	sent := false
	if _, err = a.PrepareReport(ctx, s, func() error { sent = true; return nil }); err == nil || sent {
		t.Fatal("report bypass")
	}
	must(t, b.BeginDeny(ctx, m.SubjectRef))
	requireDenied(t, a, s)
	if _, err = a.Admit(ctx, s, d, sig); err == nil || a.grantExport(ctx, m) == nil || a.Finalize(ctx, u) == nil {
		t.Fatal("withdrawn grant reused")
	}
	var n int
	must(t, a.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM synthetic_consent c WHERE tenant=? AND denied=1 AND export_bytes IS NULL AND export_until IS NULL AND NOT EXISTS(SELECT 1 FROM synthetic_withdrawal_task w WHERE w.tenant=c.tenant AND w.action='revoke_export') AND NOT EXISTS(SELECT 1 FROM synthetic_handoff h WHERE h.tenant=c.tenant)`, m.Tenant).Scan(&n))
	if n != 1 {
		t.Fatal("unexpected residual grant, task or handoff")
	}
}

func TestExportExpiry(t *testing.T) {
	ctx := t.Context()
	a, b, m := metricFixture(t, "expired-export")
	s := exportRequest(m)
	if a.grantExport(ctx, s) == nil {
		t.Fatal("wrong purpose")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if b.grantExport(cancelled, m) == nil {
		t.Fatal("cancelled SQL granted")
	}
	requireDenied(t, b, s)
	must(t, a.grantExport(ctx, m))
	d, sig, err := b.Issue(ctx, s)
	must(t, err)
	wrong := s
	wrong.PolicyVersion++
	requireDenied(t, a, wrong)
	taskSQL(t, a.db, "UPDATE synthetic_consent SET export_until=UTC_TIMESTAMP(6)-INTERVAL 1 SECOND WHERE tenant=?", m.Tenant)
	requireDenied(t, b, s)
	if _, err = b.Admit(ctx, s, d, sig); err == nil || a.grantExport(ctx, m) == nil {
		t.Fatal("expired grant refreshed")
	}
}
