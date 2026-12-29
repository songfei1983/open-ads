//go:build consentlive

package consent

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/gate"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/valkey"
	"github.com/songfei1983/open-ads/identity"
)

func replica(t *testing.T, s identity.ConsentScope, key ed25519.PrivateKey) *Synthetic {
	t.Helper()
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.DBName = "probe", os.Getenv("CONSENT_PASSWORD"), "consent"
	cfg.Net, cfg.Addr, cfg.ParseTime = "tcp", os.Getenv("CONSENT_SQL"), true
	vk := &valkey.Client{Address: os.Getenv("CONSENT_CACHE"), Password: cfg.Passwd, Timeout: time.Second}
	if !strings.HasPrefix(vk.Address, "127.0.0.1:") || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || cfg.Passwd == "" {
		t.Fatal("isolated endpoints required")
	}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(db.Close(), vk.Close()); err != nil {
			t.Error(err)
		}
	})
	a, err := NewSynthetic(db, vk, s.Tenant, s.KeyID, key.Seed())
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func requireDenied(t *testing.T, a *Synthetic, s identity.ConsentScope) {
	t.Helper()
	d, sig, err := a.Issue(t.Context(), s)
	if err == nil || sig != nil || d != (identity.ConsentDecision{}) {
		t.Fatal("expected fail closed")
	}
}

func TestConsentLive(t *testing.T) {
	ctx := t.Context()
	s, pub, key := fixture(t)
	a, b := replica(t, s, key), replica(t, s, key)
	end := time.Now().UTC().Add(10 * time.Minute).Truncate(time.Microsecond)
	if err := a.Provision(ctx, s, end); err != nil {
		t.Fatal(err)
	}
	requireDenied(t, b, s)
	if err := a.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	for _, node := range []*Synthetic{a, b} {
		d, sig, err := node.Issue(ctx, s)
		if err != nil || !d.VerifySignature(map[string]ed25519.PublicKey{s.KeyID: pub}, sig, s, time.Now(), end) {
			t.Fatal("live signature", err)
		}
	}
	wrong := s
	wrong.RequestBinding = "other/1"
	requireDenied(t, b, wrong)
	wrong = s
	wrong.ConsentRevision++
	requireDenied(t, b, wrong)
	if err := a.Provision(ctx, wrong, end); err == nil {
		t.Fatal("grant overwritten")
	}
	other := s
	other.Tenant = "fixture-b"
	c := replica(t, other, key)
	requireDenied(t, c, other)
	if err := c.Provision(ctx, other, end); err != nil {
		t.Fatal(err)
	}
	if err := c.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.BeginDeny(ctx, s.SubjectRef); err != nil {
		t.Fatal(err)
	}
	if err := b.BeginDeny(ctx, s.SubjectRef); err != nil {
		t.Fatal(err)
	}
	requireDenied(t, b, s)
	if _, _, err := c.Issue(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := a.Provision(ctx, s, end); err == nil {
		t.Fatal("tombstone overwritten")
	}
	if err := b.gate.Admit(ctx, namespace, s.SubjectRef, "old"); !errors.Is(err, gate.ErrSubjectDenied) {
		t.Fatal(err)
	}
}

func TestConsentRestart(t *testing.T) {
	ctx := t.Context()
	s, _, key := fixture(t)
	a := replica(t, s, key)
	if err := a.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	requireDenied(t, a, s)
	if err := a.gate.Admit(ctx, namespace, s.SubjectRef, "restart"); !errors.Is(err, gate.ErrSubjectDenied) {
		t.Fatal(err)
	}
	var epoch uint64
	if err := a.db.QueryRowContext(ctx, "SELECT deny_epoch FROM synthetic_consent WHERE tenant=? AND subject_ref=? AND denied=1", s.Tenant, s.SubjectRef).Scan(&epoch); err != nil || epoch != 8 {
		t.Fatalf("epoch=%d err=%v", epoch, err)
	}
	s.Tenant = "fixture-b"
	b := replica(t, s, key)
	requireDenied(t, b, s)
	if err := b.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Issue(ctx, s); err != nil {
		t.Fatal(err)
	}
}

func TestDenyOutage(t *testing.T) {
	ctx := context.Background()
	s, _, key := fixture(t)
	s.Tenant = "outage"
	a, b := replica(t, s, key), replica(t, s, key)
	if err := a.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Provision(ctx, s, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	a.gate = gate.New(&valkey.Client{Address: "127.0.0.1:0", Timeout: time.Second}, s.Tenant)
	requireDenied(t, a, s)
	if err := a.BeginDeny(ctx, s.SubjectRef); err == nil {
		t.Fatal("acknowledged unavailable cache")
	}
	requireDenied(t, b, s)
	if err := b.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.gate.Admit(ctx, namespace, s.SubjectRef, "repair"); !errors.Is(err, gate.ErrSubjectDenied) {
		t.Fatal(err)
	}
	if err := b.BeginDeny(ctx, s.SubjectRef); err != nil {
		t.Fatal(err)
	}
}

func TestConsentFailures(t *testing.T) {
	ctx := t.Context()
	s, _, key := fixture(t)
	s.Tenant = "failures"
	a := replica(t, s, key)
	if _, err := NewSynthetic(a.db, &valkey.Client{}, "other:tenant", s.KeyID, key.Seed()); err == nil {
		t.Fatal("unsafe tenant")
	}
	wrong := s
	wrong.Tenant = "other"
	requireDenied(t, a, wrong)
	wrong = s
	wrong.SubjectRef = "not-a-digest"
	requireDenied(t, a, wrong)
	if err := a.BeginDeny(ctx, wrong.SubjectRef); err == nil {
		t.Fatal("invalid subject")
	}
	if err := a.Provision(ctx, s, time.Now().Add(-time.Minute)); err == nil {
		t.Fatal("expired grant")
	}
	if err := a.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	end := time.Now().UTC().Add(30 * time.Second).Truncate(time.Microsecond)
	if err := a.Provision(ctx, s, end); err != nil {
		t.Fatal(err)
	}
	d, _, err := a.Issue(ctx, s)
	if err != nil || !d.ExpiresAt.Equal(end) {
		t.Fatal("upstream deadline", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, sig, err := a.Issue(cancelled, s); err == nil || sig != nil {
		t.Fatal("issued during SQL cancellation")
	}
	if a.BeginDeny(cancelled, s.SubjectRef) == nil || a.Recover(cancelled) == nil {
		t.Fatal("unconfirmed write or recovery")
	}
	// A separate gate client may publish a denial during the internal lookup.
	peer := replica(t, s, key)
	err = a.active(ctx, s, func(time.Time) error {
		_, denyErr := peer.gate.Deny(ctx, namespace, s.SubjectRef, "withdrawal")
		return denyErr
	})
	if !errors.Is(err, gate.ErrSubjectDenied) {
		t.Fatalf("finalize after deny: %v", err)
	}
	requireDenied(t, a, s)
}
