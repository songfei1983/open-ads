//go:build consentlive && qualitylive

package consent

import (
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

func brandFixture(t *testing.T, name string) (*Synthetic, *Synthetic, Brand, identity.ConsentScope) {
	t.Helper()
	ctx := t.Context()
	s, _, key := fixture(t)
	s.Tenant = "brand-" + name
	a, b := replica(t, s, key), replica(t, s, key)
	must(t, a.Recover(ctx))
	item := Brand{Auction: [16]byte{1}, Imp: [16]byte{2}, Advertiser: [16]byte{3}, Property: [16]byte{4}, Supply: 1, Content: 1, Classification: 2, Policy: 3, Revision: 4, Epoch: 5, Outcome: "review", Until: time.Now().UTC().Add(30 * time.Second)}
	scope, err := a.BrandScope(item)
	must(t, err)
	return a, b, item, scope
}

func TestBrandGrant(t *testing.T) {
	ctx := t.Context()
	a, b, item, s := brandFixture(t, "grant")
	requireDenied(t, a, s)
	if a.Provision(ctx, s, item.Until) == nil {
		t.Fatal("lookup granted brand")
	}
	must(t, a.GrantBrand(ctx, item, item.Until))
	d, sig, err := a.Issue(ctx, s)
	must(t, err)
	keys := map[string]ed25519.PublicKey{s.KeyID: a.authority.key.Public().(ed25519.PublicKey)}
	if !d.VerifySignature(keys, sig, s, time.Now(), item.Until) {
		t.Fatal("invalid decision")
	}
	for _, mutate := range []func(*identity.ConsentScope){
		func(x *identity.ConsentScope) { x.Recipient = "dsp-a" },
		func(x *identity.ConsentScope) { x.Purpose = "audience_disclosure" },
		func(x *identity.ConsentScope) { x.Tenant = "brand-other" },
		func(x *identity.ConsentScope) { x.RequestBinding = x.SubjectRef },
		func(x *identity.ConsentScope) { x.NormalizedDigest = x.SubjectRef },
		func(x *identity.ConsentScope) { x.PolicyVersion++ },
		func(x *identity.ConsentScope) { x.ConsentRevision++ },
		func(x *identity.ConsentScope) { x.DenyEpoch++ },
	} {
		wrong := s
		mutate(&wrong)
		requireDenied(t, b, wrong)
		if _, err = b.Admit(ctx, wrong, d, sig); err == nil {
			t.Fatal("scope mismatch")
		}
	}
	u, err := b.Admit(ctx, s, d, sig)
	must(t, err)
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	requireDenied(t, b, s)
	if b.Finalize(ctx, u) == nil {
		t.Fatal("withdrawn")
	}
	item.Content++
	if a.GrantBrand(ctx, item, item.Until) == nil {
		t.Fatal("withdrawal bypass")
	}
}

func TestBrandBinding(t *testing.T) {
	a, _, item, s := brandFixture(t, "binding")
	for _, change := range []func(*Brand){
		func(x *Brand) { x.Auction[0]++ }, func(x *Brand) { x.Imp[0]++ },
		func(x *Brand) { x.Property[0]++ }, func(x *Brand) { x.Advertiser[0]++ },
		func(x *Brand) { x.Supply++ }, func(x *Brand) { x.Classification++ }, func(x *Brand) { x.Content++ }, func(x *Brand) { x.Policy++ },
	} {
		other := item
		change(&other)
		alt, err := a.BrandScope(other)
		if err != nil || alt.RequestBinding == s.RequestBinding || alt.NormalizedDigest == s.NormalizedDigest {
			t.Fatal("binding alias")
		}
	}
	for _, v := range []string{"allow", "block"} {
		item.Outcome = v
		alt, err := a.BrandScope(item)
		if err != nil || alt.SubjectRef != s.SubjectRef || alt.NormalizedDigest == s.NormalizedDigest {
			t.Fatal("result alias")
		}
	}
	missing := item
	missing.Imp = [16]byte{}
	if _, err := a.BrandScope(missing); err == nil {
		t.Fatal("missing imp")
	}
	item.Outcome = "unknown"
	if a.GrantBrand(t.Context(), item, item.Until) == nil {
		t.Fatal("unknown result")
	}
	item.Outcome = "allow"
	item.Until = time.Now().Add(-time.Second)
	if a.GrantBrand(t.Context(), item, time.Now().Add(time.Second)) == nil {
		t.Fatal("stale classification")
	}
}
