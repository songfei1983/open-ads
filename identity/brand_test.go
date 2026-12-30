//go:build qualitylive && consentlive

package identity_test

import (
	"github.com/songfei1983/open-ads/identity"
	"testing"
)

func TestBrandProfile(t *testing.T) {
	d := exampleDecision(t)
	d.Purpose, d.Provider, d.Region, d.Recipient = "brand_disclosure", "synthetic", "test", "dsp-brand-a"
	d.RequestBinding = d.NormalizedDigest
	d.SubjectRef = d.NormalizedDigest
	if d.SigningInput() == nil {
		t.Fatal("no isolated profile")
	}
	for _, change := range []func(*identity.ConsentDecision){
		func(x *identity.ConsentDecision) { x.Region = "prod" },
		func(x *identity.ConsentDecision) { x.Provider = "partner" },
		func(x *identity.ConsentDecision) { x.Recipient = "dsp-a" },
		func(x *identity.ConsentDecision) { x.RequestBinding = "auction" },
		func(x *identity.ConsentDecision) { x.SubjectRef = "user" },
	} {
		bad := d
		change(&bad)
		if bad.SigningInput() != nil {
			t.Fatal("relaxed scope")
		}
	}
}
