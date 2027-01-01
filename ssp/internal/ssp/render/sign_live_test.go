//go:build frequencylive

package render_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	p "github.com/songfei1983/open-ads/identity/frequencyproof"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
	"os"
	"testing"
	"time"
)

func configureIssuer(t *testing.T, f *sample, r p.Route, short bool) {
	t.Helper()
	c := &f.scope.Expected
	c.TenantID = hex.EncodeToString(r.Tenant[:])
	c.DSPEndpointID = hex.EncodeToString(r.Seat[:])
	c.AuctionID = hex.EncodeToString(r.Auction[:])
	c.ImpID = hex.EncodeToString(r.Imp[:])
	c.BidID = hex.EncodeToString(r.Bid[:])
	f.scope.Upper = time.Unix(0, r.Upper).UTC()
	c.ExpiresAt = f.scope.Upper
	if short {
		c.ExpiresAt = c.ExpiresAt.Add(-time.Nanosecond)
	}
	f.scope.LatestIssue = time.Unix(0, r.Latest).UTC()
	f.scope.Generation, f.scope.Policy = r.Generation, r.Policy
	f.scope.Hold, f.scope.Opportunity = r.Hold, r.Opportunity
	store, err := ledger.NewStore(f.db, c.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	f.tracker.Store, f.tracker.TenantID = store, c.TenantID
	f.sealed, err = f.tracker.Codec.Seal(token.AudienceEvent, *c)
	if err != nil {
		t.Fatal(err)
	}
	f.scope.TokenDigest = sha256.Sum256([]byte(f.sealed))
}
func registerIssuer(t *testing.T, f *sample, r p.Route, mode string, dec *json.Decoder, enc *json.Encoder) (ed25519.PublicKey, p.Scope, func() ([]byte, error)) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	issue := func() ([]byte, error) { return f.tracker.SignTerminal(t.Context(), f.scope, r.Issuer, key) }
	if _, err = issue(); err == nil {
		t.Fatal("unregistered")
	}
	clock := func() time.Time { return f.scope.LatestIssue }
	if mode == "history" {
		clock = time.Now
	}
	if err = f.tracker.RegisterFrequency(t.Context(), f.scope, f.sealed, clock); err != nil {
		t.Fatal(err)
	}
	if _, err = issue(); err == nil {
		t.Fatal("still open")
	}
	s, err := f.scope.Registration(r.Issuer)
	if err != nil || s.Route != r {
		t.Fatal("registration", err)
	}
	if mode != "" {
		var ready bool
		if enc.Encode(pub) != nil || enc.Encode(s) != nil || dec.Decode(&ready) != nil || !ready {
			t.Fatal("pin")
		}
	}
	return pub, s, issue
}

func TestFrequencyIssuer(t *testing.T) {
	f := unregistered(t)
	var r p.Route
	mode := os.Getenv("FREQUENCY_MODE")
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	if mode == "" {
		r = p.Route{Issuer: p.ID{1}, Seat: p.ID{2}, Auction: p.ID{3}, Imp: p.ID{4}, Bid: p.ID{5}, Opportunity: f.scope.Opportunity, Hold: f.scope.Hold, Generation: 4, Policy: 7, Latest: f.scope.LatestIssue.UnixNano(), Upper: f.scope.Upper.UnixNano()}
		if _, err := hex.Decode(r.Tenant[:], []byte(f.tracker.TenantID)); err != nil {
			t.Fatal(err)
		}
	} else if err := dec.Decode(&r); err != nil {
		t.Fatal(err)
	}
	configureIssuer(t, f, r, mode == "short")
	pub, s, issue := registerIssuer(t, f, r, mode, dec, enc)
	prior := map[string]int{"accepted:1": 1, "accepted:2": 2, "accepted:3": 3}[mode]
	if prior > 0 {
		f.counts(t, prior)
		mode = "accepted"
	}
	n := prior + finishIssuer(t, f, mode)
	f.counts(t, n)
	packet, err := issue()
	if err != nil {
		t.Fatal(err)
	}
	again, err := issue()
	if err != nil || !bytes.Equal(packet, again) {
		t.Fatal("unstable", err)
	}
	if _, ok := p.Verify(pub, s, packet); !ok {
		t.Fatal("bad terminal")
	}
	f.counts(t, n)
	if mode != "" && enc.Encode(packet) != nil {
		t.Fatal("reply")
	}
}
func finishIssuer(t *testing.T, f *sample, mode string) int {
	c := f.scope.Expected
	if mode == "history" {
		time.Sleep(time.Until(f.scope.LatestIssue))
		f.send(t, time.Now().UTC(), f.sealed, c.EventKey(), 202)
		f.send(t, time.Now().UTC(), f.sealed, c.EventKey(), 200)
		return 1
	}
	if mode == "accepted" || mode == "" {
		f.send(t, c.ExpiresAt.Add(-time.Second), f.sealed, c.EventKey(), 202)
		f.send(t, c.ExpiresAt.Add(-time.Millisecond), f.sealed, c.EventKey(), 200)
		return 1
	}
	if _, err := f.tracker.SealFrequency(t.Context(), f.scope, func() time.Time { return f.scope.Upper }); err != nil {
		t.Fatal(err)
	}
	f.send(t, c.ExpiresAt, f.sealed, c.EventKey(), 400)
	return 0
}

func TestSignedClosure(t *testing.T) {
	f := unregistered(t)
	r := p.Route{Issuer: p.ID{1}, Seat: p.ID{2}, Auction: p.ID{3}, Imp: p.ID{4}, Bid: p.ID{5}, Opportunity: f.scope.Opportunity, Hold: f.scope.Hold, Generation: 4, Policy: 7, Latest: f.scope.LatestIssue.UnixNano(), Upper: f.scope.Upper.UnixNano()}
	if _, err := hex.Decode(r.Tenant[:], []byte(f.tracker.TenantID)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.scope.Registration(r.Issuer); err == nil {
		t.Fatal("ambiguous ids")
	}
	configureIssuer(t, f, r, false)
	pub, s, issue := registerIssuer(t, f, r, "", nil, nil)
	finishIssuer(t, f, "absent")
	if _, err := f.tracker.SignTerminal(t.Context(), f.scope, r.Issuer, nil); err == nil {
		t.Fatal("missing key")
	}
	b, err := issue()
	v, ok := p.Verify(pub, s, b)
	if err != nil || !ok || v.Kind != p.Absent || v.At != r.Upper {
		t.Fatal("seal", err)
	}
	f.counts(t, 0)
}
