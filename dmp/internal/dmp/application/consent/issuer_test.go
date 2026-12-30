package consent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"github.com/songfei1983/open-ads/identity"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) (identity.ConsentScope, ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return identity.ConsentScope{Tenant: "fixture-a", SubjectRef: strings.Repeat("a", 64), Provider: "partner", Purpose: "audience_lookup", Region: "test", Recipient: "ssp-a", PolicyVersion: 1, ConsentRevision: 3, DenyEpoch: 7, KeyID: "k1", RequestBinding: "auction-a/1", NormalizedDigest: strings.Repeat("b", 64)}, pub, key
}

func TestIssue(t *testing.T) {
	s, pub, key := fixture(t)
	now := time.Now().UTC()
	expiry := now.Add(time.Minute * 2)
	a := Authority{tenant: s.Tenant, keyID: s.KeyID, key: key, now: func() time.Time { return now }}
	active := func(ctx context.Context, scope identity.ConsentScope, use func(time.Time) error) error {
		return use(expiry)
	}
	a.active = active
	for _, ttl := range []time.Duration{time.Minute, 10 * time.Second} {
		if ttl < time.Minute {
			expiry = now.Add(ttl)
		}
		d, sig, err := a.Issue(t.Context(), s)
		if err != nil || !d.ExpiresAt.Equal(now.Add(ttl)) || !d.VerifySignature(map[string]ed25519.PublicKey{s.KeyID: pub}, sig, s, now, expiry) {
			t.Fatal("invalid decision", err)
		}
	}
	deny := func(scope identity.ConsentScope) {
		t.Helper()
		d, sig, err := a.Issue(t.Context(), scope)
		if err == nil || sig != nil || d != (identity.ConsentDecision{}) {
			t.Fatal("leaked rejected assertion")
		}
	}
	wrong := s
	wrong.Tenant = "foreign"
	deny(wrong)
	wrong = s
	wrong.KeyID = "unknown"
	deny(wrong)
	wrong = s
	wrong.SubjectRef = "not-a-digest"
	deny(wrong)
	expiry = now
	deny(s)
	expiry = now.Add(time.Minute)
	a.active = func(ctx context.Context, scope identity.ConsentScope, use func(time.Time) error) error {
		if err := active(ctx, scope, use); err != nil {
			return err
		}
		return errors.New("lost commit")
	}
	deny(s)
	a.active = nil
	deny(s)
}
