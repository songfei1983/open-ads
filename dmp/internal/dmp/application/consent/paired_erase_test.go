//go:build consentlive && reportlive

package consent

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"errors"
	"testing"
	"time"
)

func TestPairedErase(t *testing.T) {
	ctx := t.Context()
	k := fixtureTask()
	s, _, key := fixture(t)
	s.Tenant = k.Tenant
	a, b := replica(t, s, key), replica(t, s, key)
	hash, err := a.pairedTarget(ctx, k)
	must(t, err)
	server, client := leaf(t, x509.ExtKeyUsageServerAuth), leaf(t, x509.ExtKeyUsageClientAuth)
	pub := server.Leaf.PublicKey.(ed25519.PublicKey)
	first := startBoundEraser(t, a, k, server, client, true, hash)
	bad := k
	bad.DenyEpoch++
	if a.executePairedErase(ctx, bad, pub, first.eraseExchange) == nil {
		t.Fatal("wrong epoch")
	}
	if _, err := first.eraseExchange(ctx, eraseID(k), "ABCDEFGHIJKLMNOPQRSTUVWXYZ", true); err == nil {
		t.Fatal("legacy target")
	}
	q := eraseQueue{a, k.SubjectRef, k.Scope, pub, first.eraseExchange, false}
	must(t, q.step(ctx))
	q.paired = true
	if !errors.Is(q.step(ctx), ErrPending) {
		t.Fatal("no receipt before restart")
	}
	retry := startBoundEraser(t, b, k, server, client, false, hash)
	lookups := 0
	lookup := func(ctx context.Context, target, claim string, first bool) ([]byte, error) {
		if first {
			t.Error("second delete")
			return nil, ErrDenied
		}
		lookups++
		return retry.eraseExchange(ctx, target, claim, false)
	}
	q.a, q.exchange = b, lookup
	runUntilConfirmed(t, q, k)
	must(t, q.step(ctx))
	if a.executePairedErase(ctx, k, pub, lookup) == nil || lookups != 1 {
		t.Fatal("reopened confirmed task")
	}
	var n int
	must(t, b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM synthetic_withdrawal_task WHERE tenant=? AND subject_ref=? AND scope_digest=? AND deny_epoch=? AND action='erase_metrics' AND paired_hash=? AND state='confirmed' AND receipt IS NOT NULL`, k.Tenant, k.SubjectRef, k.Scope, k.DenyEpoch, hash).Scan(&n))
	if n != 1 {
		t.Fatal("missing receipt")
	}
	t.Log("one paired mutation, recovered by signed GET only")
}

func runUntilConfirmed(t *testing.T, q eraseQueue, k TaskKey) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- q.run(ctx, 50*time.Millisecond) }()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			t.Fatal("worker quit", err)
		case <-tick.C:
			var state string
			must(t, q.a.db.QueryRowContext(ctx, `SELECT state FROM synthetic_withdrawal_task WHERE tenant=? AND subject_ref=? AND scope_digest=? AND deny_epoch=? AND action=?`, k.Tenant, k.SubjectRef, k.Scope, k.DenyEpoch, k.Action).Scan(&state))
			if state == "confirmed" {
				cancel()
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				return
			}
		}
	}
}
