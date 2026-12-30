//go:build consentlive && reportlive

package consent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/identity"
)

func pairedGrant(t *testing.T, tenant string) (*Synthetic, *Synthetic, identity.ConsentScope, TaskKey) {
	t.Helper()
	s, _, key := fixture(t)
	adv := strings.Repeat("c", 32)
	s.Tenant, s.Provider, s.Purpose, s.Recipient = tenant, "synthetic", "attribution", "dsp-report"
	s.SubjectRef = fmt.Sprintf("%x", sha256.Sum256([]byte("fixture-report/v1/"+tenant+"/"+adv)))
	s.RequestBinding = "order/" + adv
	a, b := replica(t, s, key), replica(t, s, key)
	must(t, a.Recover(t.Context()))
	must(t, a.GrantReport(t.Context(), s))
	s.Purpose, s.Recipient = "measurement", "local-analytics"
	s.RequestBinding = "metrics/v1/USD/7d/" + s.RequestBinding + "/" + strings.Repeat("d", 32)
	must(t, a.GrantPairedMeasurement(t.Context(), s))
	return a, b, s, TaskKey{tenant, s.SubjectRef, metricScope(tenant, s.Recipient, metricSink, s.RequestBinding), 8, EraseMetrics}
}

func TestPairedMapping(t *testing.T) {
	ctx := t.Context()
	a, b, s, k := pairedGrant(t, "paired-a")
	send, err := a.PreparePairedReport(ctx, s, func() error { return ErrPending })
	must(t, err)
	if !errors.Is(send(ctx), ErrPending) {
		t.Fatal("expected lost reply")
	}
	errs := make(chan error, 2)
	for _, peer := range []*Synthetic{a, b} {
		go func() { errs <- peer.BeginDeny(ctx, s.SubjectRef) }()
	}
	must(t, <-errs)
	must(t, <-errs)
	if _, err = b.pairedTarget(ctx, k); err == nil {
		t.Fatal("unconfirmed delivery")
	}
	must(t, a.finish(ctx, s, "sending", "delivered"))
	must(t, b.BeginDeny(ctx, s.SubjectRef))
	hash, err := b.pairedTarget(ctx, k)
	if err != nil || !matchesPairedTarget(k, s, ticket(s), hash) {
		t.Fatal("missing recovered target", err)
	}
	bad := k
	bad.Tenant = "paired-b"
	if _, err = b.pairedTarget(ctx, bad); err == nil {
		t.Fatal("other tenant")
	}
	bad = k
	bad.DenyEpoch++
	if _, err = b.pairedTarget(ctx, bad); err == nil {
		t.Fatal("future epoch")
	}
	var n int
	must(t, a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_withdrawal_task WHERE tenant=? AND paired_state='sending' AND deny_epoch=8", s.Tenant).Scan(&n))
	if n != 1 {
		t.Fatal("duplicate mapping")
	}
}

func TestPairedRollback(t *testing.T) {
	ctx := t.Context()
	a, b, s, k := pairedGrant(t, "paired-b")
	send, err := a.PreparePairedReport(ctx, s, func() error { return nil })
	must(t, err)
	must(t, send(ctx))
	taskSQL(t, a.db, "UPDATE synthetic_consent SET paired_ticket=REPEAT('x',32) WHERE tenant=?", s.Tenant)
	if a.BeginDeny(ctx, s.SubjectRef) == nil {
		t.Fatal("wrong ticket accepted")
	}
	taskSQL(t, a.db, "UPDATE synthetic_consent SET paired_ticket=? WHERE tenant=?", ticket(s), s.Tenant)
	taskSQL(t, a.db, "CREATE TRIGGER reject_mapping BEFORE INSERT ON synthetic_withdrawal_task FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='mapping fault'")
	err = b.BeginDeny(ctx, s.SubjectRef)
	taskSQL(t, a.db, "DROP TRIGGER reject_mapping")
	if err == nil {
		t.Fatal("lost failure")
	}
	var blocked bool
	must(t, a.db.QueryRowContext(ctx, `SELECT deny_requested AND NOT denied AND deny_epoch=7 AND measurement_bytes IS NOT NULL AND paired_ticket IS NOT NULL AND NOT EXISTS(SELECT 1 FROM synthetic_withdrawal_task WHERE tenant=?) FROM synthetic_consent WHERE tenant=?`, s.Tenant, s.Tenant).Scan(&blocked))
	if !blocked {
		t.Fatal("partial commit")
	}
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	hash, err := b.pairedTarget(ctx, k)
	if err != nil || !matchesPairedTarget(k, s, ticket(s), hash) {
		t.Fatal("retry", err)
	}
}

func TestPairedRestart(t *testing.T) {
	s, _, key := fixture(t)
	s.Tenant = "paired-a"
	a := replica(t, s, key)
	must(t, a.Recover(t.Context()))
	var k TaskKey
	must(t, a.db.QueryRowContext(t.Context(), "SELECT tenant,subject_ref,scope_digest,deny_epoch,action FROM synthetic_withdrawal_task WHERE tenant=? AND paired_state='sending'", s.Tenant).Scan(&k.Tenant, &k.SubjectRef, &k.Scope, &k.DenyEpoch, &k.Action))
	_, err := a.pairedTarget(t.Context(), k)
	must(t, err)
}

func TestPairedIsolation(t *testing.T) {
	ctx := t.Context()
	legacy, _, ordinary := metricFixture(t, "paired-legacy")
	if _, err := legacy.PreparePairedReport(ctx, ordinary, func() error { return nil }); err == nil {
		t.Fatal("legacy receiver")
	}
	a, _, s, k := pairedGrant(t, "paired-none")
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	if _, err := a.pairedTarget(ctx, k); err == nil {
		t.Fatal("no delivery")
	}
	_, pub, _ := fixture(t)
	if a.executeErase(ctx, k, pub, func(context.Context, string, string, bool) ([]byte, error) {
		t.Fatal("legacy worker dispatched")
		return nil, nil
	}) == nil {
		t.Fatal("legacy worker claimed paired task")
	}
	var count int
	must(t, a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_withdrawal_task WHERE tenant=? AND paired_state='absent' AND claim_id IS NULL", k.Tenant).Scan(&count))
	if count != 1 {
		t.Fatal("unconfirmed task lost")
	}
}
