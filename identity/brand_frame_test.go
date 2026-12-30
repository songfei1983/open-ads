//go:build qualitylive && consentlive

package identity

import (
	"testing"
	"time"
)

func TestFrameBinding(t *testing.T) {
	f := BrandFrame{Tenant: [16]byte{1}, Auction: [16]byte{2}, Imp: [16]byte{15: 1}, Property: [16]byte{3}, Advertiser: [16]byte{4}, Content: 1, Classification: 2, Supply: 3, Policy: 4, Until: time.Now().UTC().Add(time.Minute), Outcome: "review"}
	digest := f.Digest()
	if len(digest) != 64 {
		t.Fatal("missing commitment")
	}
	for _, change := range []func(*BrandFrame){
		func(x *BrandFrame) { x.Tenant[0]++ }, func(x *BrandFrame) { x.Auction[0]++ }, func(x *BrandFrame) { x.Imp[15]++ },
		func(x *BrandFrame) { x.Property[0]++ }, func(x *BrandFrame) { x.Advertiser[0]++ }, func(x *BrandFrame) { x.Content++ },
		func(x *BrandFrame) { x.Classification++ }, func(x *BrandFrame) { x.Supply++ }, func(x *BrandFrame) { x.Policy++ },
		func(x *BrandFrame) { x.Until = x.Until.Add(time.Microsecond) }, func(x *BrandFrame) { x.Outcome = "allow" },
	} {
		other := f
		change(&other)
		if other.Digest() == digest {
			t.Fatal("alias")
		}
	}
}
