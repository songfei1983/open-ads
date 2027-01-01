//go:build frequencylive

package render_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

func TestTerminalBinding(t *testing.T) {
	f := fixture(t)
	ctx := t.Context()
	c := f.scope.Expected
	deadline := c.ExpiresAt
	clock := func() time.Time { return deadline }
	if _, err := f.tracker.SealFrequency(ctx, f.scope, func() time.Time { return deadline.Add(-1) }); err == nil {
		t.Fatal("early")
	}
	for _, edit := range []func(*sample){
		func(s *sample) { s.scope.Generation++ }, func(s *sample) { s.scope.Policy++ }, func(s *sample) { s.scope.Opportunity[1]++ },
		func(s *sample) { s.scope.TokenDigest[0]++ }, func(s *sample) { s.scope.Hold[0]++ }, func(s *sample) { s.scope.Expected.TenantID = tenantID },
		func(s *sample) { s.scope.Expected.BidID = "wrong" }, func(s *sample) { s.scope.LatestIssue = s.scope.LatestIssue.Add(-1) },
		func(s *sample) { s.scope.Upper = s.scope.Upper.Add(1) },
		func(s *sample) { s.scope.Upper = s.scope.Upper.Add(1 << 62).Add(1 << 62).Add(1 << 62).Add(1 << 62) },
	} {
		bad := *f
		edit(&bad)
		if _, err := bad.tracker.SealFrequency(ctx, bad.scope, clock); err == nil {
			t.Fatal("scope mismatch")
		}
	}
	proof, err := f.tracker.SealFrequency(ctx, f.scope, clock)
	if err != nil || !proof.Absent || proof.At != deadline || proof.EventID != "" {
		t.Fatal(proof, err)
	}
	again, err := f.tracker.SealFrequency(ctx, f.scope, func() time.Time { return deadline.Add(time.Hour) })
	if err != nil || again != proof {
		t.Fatal("unstable")
	}
	f.send(t, deadline.Add(-time.Second), f.sealed, c.EventKey(), 503)
	f.counts(t, 0)
}

func TestAcceptanceWinsLock(t *testing.T) {
	f := fixture(t)
	c := f.scope.Expected
	first := c.ExpiresAt.Add(-time.Minute - time.Nanosecond)
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan int, 1)
	go func() { done <- f.post(t, func() time.Time { close(entered); <-release; return first }) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("clock never reached")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err := f.tracker.SealFrequency(ctx, f.scope, func() time.Time { return c.ExpiresAt })
	close(release)
	if !errors.Is(err, context.DeadlineExceeded) || <-done != 202 {
		t.Fatal("did not serialize", err)
	}
	f.send(t, first.Add(time.Second), f.sealed, c.EventKey(), 200)
	proof, err := f.tracker.SealFrequency(t.Context(), f.scope, func() time.Time { return c.ExpiresAt })
	if err != nil || proof.Absent || proof.At != first || proof.EventID == "" {
		t.Fatal(proof, err)
	}
	f.counts(t, 1)
}

func TestLegacyCannotProve(t *testing.T) {
	f := fixture(t)
	c := f.scope.Expected
	c.ExpiresAt = time.Now().UTC().Add(time.Hour)
	sealed, err := f.tracker.Codec.Seal(token.AudienceEvent, c)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := serve(t, &f.tracker, token.AudienceEvent, sealed)
	if w.Code == 202 {
		t.Fatal("legacy bypass")
	}
	f.counts(t, 0)
}

func (f *sample) post(t *testing.T, clock func() time.Time) int {
	ts := httptest.NewServer(f.tracker.FrequencyHandler(f.scope, clock))
	defer ts.Close()
	body, err := json.Marshal(map[string]string{"event_token": f.sealed, "event_id": f.scope.Expected.EventKey()})
	if err != nil {
		return 0
	}
	req, err := http.NewRequestWithContext(t.Context(), "POST", ts.URL+"/sdk/v1/impressions", bytes.NewReader(body))
	if err != nil {
		return 0
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		return 0
	}
	if err = resp.Body.Close(); err != nil {
		return 0
	}
	return resp.StatusCode
}

func TestRegistrationFence(t *testing.T) {
	f := unregistered(t)
	ctx := t.Context()
	at := func() time.Time { return f.scope.LatestIssue }
	if err := f.tracker.RegisterFrequency(ctx, f.scope, f.sealed, func() time.Time { return at().Add(1) }); err == nil {
		t.Fatal("late registration")
	}
	if err := f.tracker.RegisterFrequency(ctx, f.scope, "wrong", at); err == nil {
		t.Fatal("wrong token")
	}
	bad := f.scope
	bad.Expected.AuctionID = "other"
	if err := f.tracker.RegisterFrequency(ctx, bad, f.sealed, at); err == nil {
		t.Fatal("unexpected auction")
	}
	if err := f.tracker.RegisterFrequency(ctx, f.scope, f.sealed, at); err != nil {
		t.Fatal(err)
	}
	if err := f.tracker.RegisterFrequency(ctx, f.scope, f.sealed, at); err == nil {
		t.Fatal("duplicate register")
	}
	if _, err := f.tracker.SealFrequency(ctx, f.scope, nil); err == nil {
		t.Fatal("no clock")
	}
	f.send(t, at().Add(-1), f.sealed, f.scope.Expected.EventKey(), 503)
	f.counts(t, 0)
}

func TestSealWinsLock(t *testing.T) {
	f := fixture(t)
	deadline := f.scope.Expected.ExpiresAt
	receiver := *f
	pool := frequencyDB(t)
	pool.SetMaxOpenConns(1)
	var id uint64
	if err := pool.QueryRowContext(t.Context(), "SELECT CONNECTION_ID()").Scan(&id); err != nil {
		t.Fatal(err)
	}
	store, err := ledger.NewStore(pool, f.tracker.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	receiver.tracker.Store = store
	entered, release := make(chan struct{}), make(chan struct{})
	finished := make(chan bool, 1)
	go func() {
		proof, err := f.tracker.SealFrequency(t.Context(), f.scope, func() time.Time { close(entered); <-release; return deadline })
		finished <- err == nil && proof.Absent && proof.At.Equal(deadline)
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("seal never locked")
	}
	response := make(chan int, 1)
	go func() { response <- receiver.post(t, func() time.Time { return deadline.Add(-1) }) }()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var waiting bool
	for !waiting {
		err := f.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.PROCESSLIST
WHERE ID=? AND COMMAND='Execute' AND INFO LIKE 'SELECT issued_ns,closed_ns FROM fc_gate%')`, id).Scan(&waiting)
		if err != nil {
			close(release)
			t.Fatal(err)
		}
		if !waiting {
			time.Sleep(15 * time.Millisecond)
		}
	}
	close(release)
	if !<-finished || <-response != 503 {
		t.Fatal("seal did not fence acceptance")
	}
	f.counts(t, 0)
}

func TestSealRollback(t *testing.T) {
	f := fixture(t)
	ctx := t.Context()
	deadline := f.scope.Expected.ExpiresAt
	_, err := f.db.ExecContext(ctx, `CREATE TRIGGER fail_seal AFTER UPDATE ON fc_gate FOR EACH ROW BEGIN IF NEW.closed_ns IS NOT NULL AND NEW.tenant_id=UNHEX('`+f.tracker.TenantID+`') THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='seal failed'; END IF; END`)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, e := f.db.ExecContext(context.WithoutCancel(ctx), "DROP TRIGGER fail_seal"); e != nil {
			t.Error(e)
		}
	})
	proof, err := f.tracker.SealFrequency(ctx, f.scope, func() time.Time { return deadline })
	if err == nil || proof.Absent || proof.EventID != "" {
		t.Fatal("uncommitted evidence")
	}
	var n int
	if err = f.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM fc_gate WHERE tenant_id=UNHEX(?) AND closed_ns IS NULL", f.tracker.TenantID).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
