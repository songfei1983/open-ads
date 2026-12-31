//go:build frequencylive

package frequencyproof

import (
	"crypto/ed25519"
	"testing"
)

func TestPinned(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	s := Scope{Route: Route{Issuer: ID{1}, Seat: ID{2}, Tenant: ID{3}, Opportunity: ID{4}, Auction: ID{5}, Imp: ID{6}, Bid: ID{7}, Hold: Digest{8}, Generation: 9, Policy: 10, Latest: 11, Upper: 14}, Source: Digest{9}, Binding: Digest{10}, Claims: Digest{11}, Deadline: 13}
	f := Fact{Scope: s, Kind: Accepted, Event: ID{10}, At: 12}
	sign := func(x Fact) []byte {
		body := x.Input()
		return append(body, ed25519.Sign(key, body)...)
	}
	packet := sign(f)
	if got, ok := Verify(pub, s, packet); !ok || got != f {
		t.Fatal("valid")
	}
	for i := range packet {
		packet[i] ^= 1
		if _, ok := Verify(pub, s, packet); ok {
			t.Fatal(i)
		}
		packet[i] ^= 1
	}
	for _, mutate := range []func(*Fact){
		func(v *Fact) { v.Issuer[0]++ }, func(v *Fact) { v.Seat[0]++ }, func(v *Fact) { v.Tenant[0]++ }, func(v *Fact) { v.Opportunity[0]++ },
		func(v *Fact) { v.Hold[0]++ }, func(v *Fact) { v.Generation++ }, func(v *Fact) { v.Policy++ }, func(v *Fact) { v.Auction[0]++ },
		func(v *Fact) { v.Imp[0]++ }, func(v *Fact) { v.Bid[0]++ }, func(v *Fact) { v.Source[0]++ }, func(v *Fact) { v.Claims[0]++ },
		func(v *Fact) { v.Binding[0]++ }, func(v *Fact) { v.At = v.Deadline }, func(v *Fact) { v.Kind = 0 }, func(v *Fact) { v.Event = ID{} },
	} {
		bad := f
		mutate(&bad)
		if _, ok := Verify(pub, s, sign(bad)); ok {
			t.Fatal("wrong claims")
		}
	}
	if _, ok := Verify(nil, s, packet); ok {
		t.Fatal("missing key")
	}
	for _, mut := range []func(*Fact){func(v *Fact) { v.Tenant = ID{} }, func(v *Fact) { v.Binding = Digest{} }, func(v *Fact) { v.Latest = v.Deadline }} {
		bad := f
		mut(&bad)
		if _, ok := Verify(pub, bad.Scope, sign(bad)); ok {
			t.Fatal("invalid registration")
		}
	}
	f.Kind = Absent
	f.At = s.Deadline
	if _, ok := Verify(pub, s, sign(f)); !ok {
		t.Fatal("absent")
	}
	f.At--
	if _, ok := Verify(pub, s, sign(f)); ok {
		t.Fatal("early")
	}
}
