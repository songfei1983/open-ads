//go:build !qualitylive || !consentlive

package identity_test

import "testing"

func TestBrandDisabled(t *testing.T) {
	d := exampleDecision(t)
	d.Purpose, d.Provider, d.Region, d.Recipient = "brand_disclosure", "synthetic", "test", "dsp-brand-a"
	d.RequestBinding = d.NormalizedDigest
	d.SubjectRef = d.NormalizedDigest
	if d.SigningInput() != nil {
		t.Fatal("brand enabled outside paired tags")
	}
}
