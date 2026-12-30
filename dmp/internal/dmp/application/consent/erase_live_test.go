//go:build consentlive && reportlive

package consent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestEraseClaim(t *testing.T) {
	ctx := t.Context()
	a, b, s := metricFixture(t, "claim-test")
	k := TaskKey{s.Tenant, s.SubjectRef, metricScope(s.Tenant, s.Recipient, metricSink, s.RequestBinding), 8, EraseMetrics}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	var sends atomic.Int32
	send := func(_ context.Context, _, claim string, first bool) ([]byte, error) {
		if first {
			sends.Add(1)
		}
		return nil, ErrPending
	}
	if a.executeErase(ctx, k, pub, send) == nil {
		t.Fatal("missing denial")
	}
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	for _, change := range []func(*TaskKey){
		func(x *TaskKey) { x.Tenant = "other" }, func(x *TaskKey) { x.SubjectRef = strings.Repeat("f", 64) },
		func(x *TaskKey) { x.DenyEpoch-- }, func(x *TaskKey) { x.Scope = strings.Repeat("0", 64) },
		func(x *TaskKey) { x.Action = RevokeExport },
	} {
		wrong := k
		change(&wrong)
		if a.executeErase(ctx, wrong, pub, send) == nil {
			t.Fatal("foreign claim accepted")
		}
	}
	if sends.Load() != 0 {
		t.Fatal("unauthorized dispatch")
	}
	results := make(chan error, 2)
	for _, node := range []*Synthetic{a, b} {
		go func() { results <- node.executeErase(ctx, k, pub, send) }()
	}
	for range 2 {
		if !errors.Is(<-results, ErrPending) {
			t.Fatal("expected pending")
		}
	}
	if sends.Load() != 1 {
		t.Fatal("duplicate dispatch")
	}
	bad := func(_ context.Context, _, id string, first bool) ([]byte, error) {
		if first {
			t.Fatal("blind resend")
		}
		return ed25519.Sign(key, []byte("foreign")), nil
	}
	if !errors.Is(a.executeErase(ctx, k, pub, bad), ErrPending) {
		t.Fatal("untrusted receipt")
	}
	checkTask(t, a, s, "pending")
}

func TestEraseBlocked(t *testing.T) {
	a, _, s := metricFixture(t, "blocked-test")
	ctx := t.Context()
	fn, err := a.PrepareReport(ctx, s, func() error { return ErrPending })
	must(t, err)
	if !errors.Is(fn(ctx), ErrPending) {
		t.Fatal("expected unknown delivery")
	}
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	k := TaskKey{s.Tenant, s.SubjectRef, metricScope(s.Tenant, s.Recipient, metricSink, s.RequestBinding), 8, EraseMetrics}
	if a.executeErase(ctx, k, make(ed25519.PublicKey, 32), func(context.Context, string, string, bool) ([]byte, error) {
		t.Fatal("pending dispatch")
		return nil, nil
	}) == nil {
		t.Fatal("not drained")
	}
	checkTask(t, a, s, "pending")
}

// Pinned to the first approved synthetic campaign in reportSources. Derive it
// independently from the fixture configuration, not from the task table.
func fixtureTask() TaskKey {
	tenant, advertiser := strings.Repeat("0", 31)+"1", "018f7a3b2c9d7e1fa3b4c5d6e7f89010"
	binding := "metrics/v1/USD/7d/order/" + advertiser + "/21" + strings.Repeat("0", 30)
	subject := fmt.Sprintf("%x", sha256.Sum256([]byte("fixture-report/v1/"+tenant+"/"+advertiser)))
	return TaskKey{tenant, subject, metricScope(tenant, "local-analytics", metricSink, binding), 2, EraseMetrics}
}

func TestEraseDelivery(t *testing.T) {
	ctx := t.Context()
	k := fixtureTask()
	s, _, key := fixture(t)
	s.Tenant = k.Tenant
	a, b := replica(t, s, key), replica(t, s, key)
	client, server := leaf(t, x509.ExtKeyUsageClientAuth), leaf(t, x509.ExtKeyUsageServerAuth)
	pub := server.Leaf.PublicKey.(ed25519.PublicKey)
	if !t.Run("two_processes", func(t *testing.T) { raceConsumers(t, a, k, server, client) }) {
		t.FailNow()
	}
	journal := intentDB(t)
	var missing int
	must(t, journal.QueryRowContext(ctx, "SELECT count(*) FROM intents WHERE target=? AND receipt IS NULL", eraseID(k)).Scan(&missing))
	if missing != 1 {
		t.Fatal("missing interrupted intent")
	}
	var n int
	const pendingSQL = "SELECT COUNT(*) FROM synthetic_withdrawal_task WHERE tenant=? AND subject_ref=? AND scope_digest=? AND deny_epoch=? AND action=? AND state='pending' AND claim_id IS NOT NULL AND receipt IS NULL"
	err := b.db.QueryRowContext(ctx, pendingSQL, k.Tenant, k.SubjectRef, k.Scope, k.DenyEpoch, k.Action).Scan(&n)
	if err != nil || n != 1 {
		t.Fatal("missing pending claim")
	}
	retry := startEraser(t, b, k, server, client, false)
	if os.Getenv("LOSE_WITNESS") == "yes" {
		q := eraseQueue{b, k.SubjectRef, k.Scope, pub, retry.eraseExchange, false}
		for range 2 {
			if !errors.Is(q.step(ctx), ErrPending) {
				t.Fatal("zero rows incorrectly confirmed")
			}
		}
		must(t, b.db.QueryRowContext(ctx, pendingSQL, k.Tenant, k.SubjectRef, k.Scope, k.DenyEpoch, k.Action).Scan(&n))
		if n != 1 {
			t.Fatal("unproven deletion lost pending claim")
		}
		t.Log("absent witness remains pending")
		return
	}
	verifyReconciliation(t, a, b, k, pub, retry)
}

func verifyReconciliation(t *testing.T, a, b *Synthetic, k TaskKey, pub ed25519.PublicKey, retry *Outbound) {
	t.Helper()
	ctx := t.Context()
	var err error
	var n int
	queries := 0
	reconcile := func(ctx context.Context, target, id string, post bool) ([]byte, error) {
		if post {
			t.Fatal("blind resubmission")
		}
		queries++
		return retry.eraseExchange(ctx, target, id, false)
	}
	taskSQL(t, b.db, "CREATE TRIGGER reject_ack BEFORE UPDATE ON synthetic_withdrawal_task FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='receipt fault'")
	err = b.executeErase(ctx, k, pub, reconcile)
	taskSQL(t, b.db, "DROP TRIGGER reject_ack")
	if !errors.Is(err, ErrPending) {
		t.Fatal("confirmed without durable acknowledgement")
	}
	must(t, b.executeErase(ctx, k, pub, reconcile))
	must(t, a.executeErase(ctx, k, pub, reconcile))
	if !errors.Is(b.executeErase(ctx, k, make(ed25519.PublicKey, 32), reconcile), ErrDenied) {
		t.Fatal("receipt accepted with foreign key")
	}
	if queries != 2 {
		t.Fatal("receipt replay")
	}
	err = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM synthetic_withdrawal_task WHERE tenant=? AND subject_ref=? AND scope_digest=? AND deny_epoch=2 AND action='erase_metrics' AND state='confirmed' AND receipt IS NOT NULL`, k.Tenant, k.SubjectRef, k.Scope).Scan(&n)
	if err != nil || n != 1 {
		t.Fatal("missing confirmed receipt")
	}
}

func TestEraseStale(t *testing.T) {
	a, _, s := metricFixture(t, "stale-task")
	ctx := t.Context()
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	k := TaskKey{s.Tenant, s.SubjectRef, metricScope(s.Tenant, s.Recipient, metricSink, s.RequestBinding), 7, EraseMetrics}
	taskSQL(t, a.db, `INSERT INTO synthetic_withdrawal_task(tenant,subject_ref,scope_digest,deny_epoch,action) VALUES(?,?,?,?,?)`, k.Tenant, k.SubjectRef, k.Scope, k.DenyEpoch, k.Action)
	never := func(context.Context, string, string, bool) ([]byte, error) {
		t.Fatal("stale task executed")
		return nil, nil
	}
	if !errors.Is(a.executeErase(ctx, k, make(ed25519.PublicKey, 32), never), ErrDenied) {
		t.Fatal("stale epoch accepted")
	}
	var n int
	err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_withdrawal_task WHERE tenant=? AND claim_id IS NULL", k.Tenant).Scan(&n)
	if err != nil || n != 2 {
		t.Fatal("unexpected claim")
	}
}
