package frequency

import (
	"testing"
	"time"
)

func TestLateAccepted(t *testing.T) {
	r := request()
	r.Skew = time.Second
	p, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	state := p.initial()
	if state.expire(p.PendingAt().Add(-time.Nanosecond)).phase != held {
		t.Fatal("early expiry")
	}
	state = state.expire(p.PendingAt())
	if state.phase != expiredPending || !state.occupied() {
		t.Fatal("unknown released")
	}
	proof := receipt{Bid: r.Bid, Generation: r.Generation, Proof: ID{11}, Kind: accepted, At: r.Deadline}
	done, delta, err := state.apply(proof)
	if err != nil || done.phase != committed || len(delta) != 3 || delta[0].Key.Start != r.Deadline || done.occupied() {
		t.Fatal("wrong actual day")
	}
	_, delta, err = done.apply(proof)
	if err != nil || len(delta) != 0 {
		t.Fatal("replay")
	}
	proof.Proof[0]++
	if _, _, err = done.apply(proof); err == nil {
		t.Fatal("conflicting event")
	}
}

func TestCorrection(t *testing.T) {
	r := request()
	p, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	pending := p.initial().expire(p.PendingAt())
	negative := receipt{Bid: r.Bid, Generation: r.Generation, Kind: noAcceptance, Proof: ID{11}, At: r.Deadline}
	released, _, err := pending.apply(negative)
	if err != nil || released.occupied() {
		t.Fatal("release")
	}
	late := negative
	late.Kind = accepted
	late.Proof = ID{12}
	late.At = r.Earliest
	corrected, delta, err := released.apply(late)
	if err != nil || !corrected.anomaly || len(delta) != 3 {
		t.Fatal("late fact dropped")
	}
	result := delta[2].count(3)
	if result.Committed != 4 || result.Overage != 1 || !result.Frozen {
		t.Fatal("overage")
	}
	if _, more, e := corrected.apply(late); e != nil || len(more) != 0 {
		t.Fatal("duplicate correction")
	}
}

func TestFence(t *testing.T) {
	r := request()
	p, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	pending := p.initial().expire(p.PendingAt())
	for _, edit := range []func(*receipt){
		func(f *receipt) { f.Generation++ }, func(f *receipt) { f.Tenant[0]++ }, func(f *receipt) { f.Proof = ID{} },
		func(f *receipt) { f.Kind = accepted }, func(f *receipt) { f.At = r.Earliest }, func(f *receipt) { f.Kind = 0 },
	} {
		f := receipt{Bid: r.Bid, Generation: r.Generation, Kind: noAcceptance, Proof: ID{11}, At: r.Deadline}
		edit(&f)
		next, delta, e := pending.apply(f)
		if e == nil || !next.occupied() || len(delta) != 0 {
			t.Fatal("unsafe transition")
		}
	}
}

func TestCapacity(t *testing.T) {
	r := request()
	r.Skew = time.Second
	p, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[Key]usage{}
	if p.fits(counts) {
		t.Fatal("unknown treated as zero")
	}
	for _, h := range p.Holds() {
		counts[h.Key] = usage{Committed: 1, Active: 1, CurrentCap: h.Cap, Generation: r.Generation, Version: r.PolicyVersion}
	}
	if !p.fits(counts) {
		t.Fatal("third slot")
	}
	key := p.Holds()[5].Key
	base := counts[key]
	for _, edit := range []func(*usage){
		func(u *usage) { u.Active++ }, func(u *usage) { u.CurrentCap = 2 }, func(u *usage) { u.Uncertain = 1; u.Active = 0 },
		func(u *usage) { u.Frozen = true }, func(u *usage) { u.Generation++ }, func(u *usage) { u.Version++ },
		func(u *usage) { u.Committed = ^uint64(0) },
	} {
		v := base
		edit(&v)
		counts[key] = v
		if p.fits(counts) {
			t.Fatal("unsafe admission")
		}
	}
}
