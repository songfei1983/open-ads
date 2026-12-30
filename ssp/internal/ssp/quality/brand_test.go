package quality

import (
	"testing"
	"time"
)

func TestBrandScope(t *testing.T) {
	at := time.Now().UTC()
	key := ContentKey{Scope{Ref{1}, Ref{2}}, "publisher.test", 3}
	p := Suitability{key.Scope.Tenant, Ref{4}, 1, key.Host, Low}
	c := Classification{key, "3.0", "1", Moderate, 1, at, at.Add(time.Minute)}
	publish, read := BrandSlot(key, p)
	check := func(k ContentKey, a Ref, now time.Time, want Outcome) {
		t.Helper()
		if got := read(k, a, now); got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	}
	check(key, p.Advertiser, at, Unknown)
	if !publish(c) {
		t.Fatal("publish")
	}
	check(key, p.Advertiser, at, Review)
	check(key, p.Advertiser, c.Until, Unknown)
	check(key, p.Advertiser, at.Add(-time.Second), Unknown)
	check(key, Ref{8}, at, Unknown)
	for _, other := range []ContentKey{{Scope{Ref{9}, Ref{2}}, key.Host, 3}, {Scope{Ref{1}, Ref{8}}, key.Host, 3}, {key.Scope, "other.test", 3}, {key.Scope, key.Host, 4}} {
		check(other, p.Advertiser, at, Unknown)
	}
	c.Revision++
	c.Risk = High
	if !publish(c) || publish(c) {
		t.Fatal("revision")
	}
	check(key, p.Advertiser, at, Block)
	c.Revision++
	c.Risk = Low
	if !publish(c) {
		t.Fatal("low")
	}
	check(key, p.Advertiser, at, Allow)
	p.AllowedHost = "other.test"
	put, other := BrandSlot(key, p)
	if !put(c) || other(key, p.Advertiser, at) != Block {
		t.Fatal("domain")
	}
	for _, change := range []func(*Classification){
		func(x *Classification) { x.Category = "99999" }, func(x *Classification) { x.Taxonomy = "2.0" }, func(x *Classification) { x.Risk = 0 }, func(x *Classification) { x.Until = x.From }, func(x *Classification) { x.Key.Host = "other.test" },
	} {
		bad := c
		bad.Revision++
		change(&bad)
		set, get := BrandSlot(key, p)
		if set(bad) || get(key, p.Advertiser, at) != Unknown {
			t.Fatal("invalid")
		}
	}
}

func TestBrandRevise(t *testing.T) {
	at := time.Now().UTC()
	key := ContentKey{Scope{Ref{1}, Ref{2}}, "publisher.test", 3}
	p := Suitability{key.Scope.Tenant, Ref{4}, 1, key.Host, Low}
	c := Classification{key, "3.0", "1", Low, 1, at, at.Add(time.Minute)}
	publish, read := BrandSlot(key, p)
	if !publish(c) {
		t.Fatal("initial")
	}
	next := c
	next.Revision++
	next.Category = "unsupported"
	done := make(chan bool, 1)
	go func() { done <- publish(next) }()
	if got := read(key, p.Advertiser, at); got != Allow && got != Unknown {
		t.Fatal(got)
	}
	if <-done || publish(c) || read(key, p.Advertiser, at) != Unknown {
		t.Fatal("stale release restored")
	}
	p.Tenant = Ref{5}
	bad, _ := BrandSlot(key, p)
	if bad(c) {
		t.Fatal("foreign policy")
	}
}
