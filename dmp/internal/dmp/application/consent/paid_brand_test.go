//go:build consentlive && qualitylive && paidbrand

package consent

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

// Only the private control pipe selects the approved opportunity. Never decode
// a policy, decision or evidence from the media request.
func TestPaidBrandAuthority(t *testing.T) {
	ctx := t.Context()
	var pin struct {
		Tenant, Auction, Property, Advertiser [16]byte
		Until                                 time.Time
	}
	in := json.NewDecoder(io.LimitReader(os.Stdin, 2048))
	in.DisallowUnknownFields()
	must(t, in.Decode(&pin))
	if pin.Tenant == ([16]byte{}) || pin.Until.After(time.Now().Add(time.Minute)) {
		t.Fatal("fixture scope")
	}
	item := Brand{Auction: pin.Auction, Property: pin.Property, Advertiser: pin.Advertiser, Imp: [16]byte{15: 1}, Content: 1, Classification: 2, Supply: 1, Policy: 3, Outcome: "review", Until: pin.Until, Revision: 4, Epoch: 5}
	base, _, key := fixture(t)
	base.Tenant = hex.EncodeToString(pin.Tenant[:])
	a, b := replica(t, base, key), replica(t, base, key)
	must(t, a.Recover(ctx))
	scope, err := a.BrandScope(item)
	must(t, err)
	dst := brandPeer(t, b, item, scope, false)
	expected := identity.BrandFrame{Tenant: pin.Tenant, Auction: item.Auction, Imp: item.Imp, Property: item.Property, Advertiser: item.Advertiser, Content: item.Content, Classification: item.Classification, Supply: item.Supply, Policy: item.Policy, Outcome: item.Outcome, Until: item.Until}
	out := json.NewEncoder(os.Stdout)
	serveFrame(t, out, expected, a, b, scope, dst)
	read := func(v any) { must(t, in.Decode(v)) }
	exerciseGrant(t, ctx, read, out, a, b, item, scope, dst)
	var ack string
	read(&ack)
	if ack != "receipt" {
		t.Fatal("missing confirmation")
	}
	must(t, dst.Reconcile(ctx, scope))
	drained(t, a, scope, true)
	must(t, out.Encode(expected.Digest()))
}
