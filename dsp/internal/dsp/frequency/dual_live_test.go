//go:build frequencylive

package frequency

import "testing"

func TestDualAdmission(t *testing.T) {
	k := attemptKey{request().Generation, request().PolicyVersion, request().Bid, "res-test", [32]byte{1}}
	b := budgetResult{k, confirmed, [32]byte{2}}
	f := frequencyResult{k, confirmed}
	proof := neverIssued{k, b.receipt, [32]byte{3}}
	for _, first := range []verdict{unknown, refused, confirmed, 99} {
		for _, second := range []verdict{unknown, refused, confirmed, 99} {
			x, y := b, f
			x.status = first
			y.status = second
			want := observeOnly
			if first == confirmed && second == confirmed {
				want = dualReady
			}
			if got := coordinate(k, x, y, nil); got != want {
				t.Fatal(first, second, got)
			}
		}
	}
	f.status = refused
	if coordinate(k, b, f, &proof) != compensationCandidate {
		t.Fatal("exact proof")
	}
	f.status = unknown
	if coordinate(k, b, f, &proof) != observeOnly {
		t.Fatal("unknown")
	}
	f.status = confirmed
	if coordinate(k, b, f, &proof) != observeOnly {
		t.Fatal("sealed")
	}
}

func TestDualBinding(t *testing.T) {
	k := attemptKey{request().Generation, request().PolicyVersion, request().Bid, "res-a", [32]byte{1}}
	b := budgetResult{k, confirmed, [32]byte{2}}
	f := frequencyResult{k, confirmed}
	for _, edit := range []func(*attemptKey){
		func(x *attemptKey) { x.Tenant[0]++ }, func(x *attemptKey) { x.Opportunity[0]++ },
		func(x *attemptKey) { x.Auction[0]++ }, func(x *attemptKey) { x.Imp[0]++ },
		func(x *attemptKey) { x.Bid.Bid[0]++ }, func(x *attemptKey) { x.reservation += "x" }, func(x *attemptKey) { x.hold[0]++ },
	} {
		bad := k
		edit(&bad)
		if coordinate(bad, b, f, nil) != observeOnly {
			t.Fatal("cross attempt")
		}
	}
	f.status = refused
	for _, p := range []neverIssued{{k, b.receipt, [32]byte{}}, {k, [32]byte{3}, [32]byte{4}}, {attemptKey{}, b.receipt, [32]byte{4}}} {
		if coordinate(k, b, f, &p) != observeOnly {
			t.Fatal("bad proof")
		}
	}
}
