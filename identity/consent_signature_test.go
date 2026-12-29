package identity_test

import (
	"bytes"
	"crypto/ed25519"
	"os"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

func TestConsentSignature(t *testing.T) {
	d := exampleDecision(t)
	gold, err := os.ReadFile("testdata/consent-v1.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(d.SigningInput(), gold) {
		t.Fatal("canonical bytes changed")
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, gold)
	keys := map[string]ed25519.PublicKey{d.KeyID: pub}
	verify := func(c identity.ConsentDecision, s identity.ConsentScope, now time.Time) bool {
		return c.VerifySignature(keys, sig, s, now, d.ExpiresAt)
	}
	if !verify(d, d.ConsentScope, d.IssuedAt) || verify(d, d.ConsentScope, d.ExpiresAt) {
		t.Fatal("window")
	}
	c := d
	c.IssuedAt = c.IssuedAt.In(time.FixedZone("offset", 3600))
	if !verify(c, d.ConsentScope, d.IssuedAt) {
		t.Fatal("noncanonical timezone")
	}
	scope := d.ConsentScope
	scope.RequestBinding = "other/1"
	if verify(d, scope, d.IssuedAt) {
		t.Fatal("rebound request")
	}
	for _, change := range []func(*identity.ConsentDecision){
		func(c *identity.ConsentDecision) { c.RequestBinding = "other/1" },
		func(c *identity.ConsentDecision) { c.DenyEpoch++ },
		func(c *identity.ConsentDecision) { c.Tenant = "fixture-b" },
		func(c *identity.ConsentDecision) { c.Recipient = "other" },
		func(c *identity.ConsentDecision) { c.PolicyVersion++ },
		func(c *identity.ConsentDecision) { c.ConsentRevision++ },
		func(c *identity.ConsentDecision) { c.Purpose = "frequency" },
		func(c *identity.ConsentDecision) { c.SchemaVersion++ },
		func(c *identity.ConsentDecision) { c.ExpiresAt = c.ExpiresAt.Add(-time.Nanosecond) },
	} {
		changed := d
		change(&changed)
		if verify(changed, changed.ConsentScope, d.IssuedAt) {
			t.Fatal("tampered claims")
		}
	}
	delete(keys, d.KeyID)
	if verify(d, d.ConsentScope, d.IssuedAt) {
		t.Fatal("unknown key")
	}
	keys[d.KeyID] = pub[:2]
	if verify(d, d.ConsentScope, d.IssuedAt) {
		t.Fatal("short key")
	}
	keys[d.KeyID] = pub
	sig[0] ^= 1
	if verify(d, d.ConsentScope, d.IssuedAt) {
		t.Fatal("tampered signature")
	}
}
