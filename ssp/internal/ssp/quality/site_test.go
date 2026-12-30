package quality

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/schain"
)

const host = "publisher.test"
const records = `{"sellers":[{"seller_id":"1","seller_type":"PUBLISHER"}]}`

func release(e Event) Release {
	return Release{Scope: e.Scope, Host: host, Version: 3, Evidence: Ref{10}, AsOf: now, ExpiresAt: now.Add(time.Minute),
		Ads: "a.test, 1, DIRECT\n", Sellers: map[string]string{"a.test": records, "b.test": `{"sellers":[{"seller_id":"2","seller_type":"INTERMEDIARY"}]}`}}
}

func TestRefreshBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Release)
		want Trust
	}{
		{"trusted", func(*Release) {}, Authorized},
		{"foreign", func(r *Release) { r.Scope.Tenant = Ref{6} }, Unverified},
		{"different site", func(r *Release) { r.Host = "other.test" }, Unverified},
		{"missing file", func(r *Release) { delete(r.Sellers, "a.test") }, Unverified},
		{"seller", func(r *Release) { r.Sellers["a.test"] = strings.Replace(records, `"1"`, `"7"`, 1) }, Unauthorized},
		{"direct", func(r *Release) { r.Ads = "a.test, 1, RESELLER" }, Unauthorized},
		{"role", func(r *Release) { r.Sellers["a.test"] = strings.Replace(records, "PUBLISHER", "INTERMEDIARY", 1) }, Unauthorized},
		{"ads malformed", func(r *Release) { r.Ads = "a.test, 1, DIRECT\ninvalid" }, Unverified},
		{"ads duplicate", func(r *Release) { r.Ads += r.Ads }, Unverified},
		{"json duplicate", func(r *Release) {
			r.Sellers["a.test"] = strings.Replace(records, `"seller_id"`, `"seller_id":"2","seller_id"`, 1)
		}, Unverified},
		{"trailing", func(r *Release) { r.Sellers["a.test"] += "{}" }, Unverified},
		{"oversize", func(r *Release) { r.Sellers["a.test"] = strings.Repeat(" ", 65537) }, Unverified},
		{"oversize ads", func(r *Release) { r.Ads = strings.Repeat(" ", 65537) }, Unverified},
		{"oversize line", func(r *Release) { r.Ads += strings.Repeat("x", 1025) }, Unverified},
		{"future", func(r *Release) { r.AsOf = now.Add(time.Second) }, Unverified},
		{"expired", func(r *Release) { r.ExpiresAt = now }, Unverified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, m := fixture(t)
			r := release(e)
			tc.edit(&r)
			c := NewSite(e.Scope, host, m.Path, func(context.Context) (Release, error) { return r, nil })
			err := c.Refresh(t.Context(), now)
			if (err != nil) != (tc.want == Unverified) || c.Check(e.Scope, e.Supply, now).State != tc.want {
				t.Fatal("wrong refresh outcome", err)
			}
		})
	}
}

func TestReviewOnly(t *testing.T) {
	e, m := fixture(t)
	r := release(e)
	x := Exception{Scope: e.Scope, Version: r.Version, Ticket: Ref{7}, Reason: "ownership_review", Until: now.Add(time.Second)}
	r.Exception = x
	c := NewSite(e.Scope, host, m.Path, func(context.Context) (Release, error) { return r, nil })
	if err := c.Refresh(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	s := Shadow{Version: 5, Supply: c}
	d := s.Evaluate(e, now)
	if d.Outcome != Review || d.Supply.Exception != x || d.ExpiresAt != x.Until {
		t.Fatal("missing review")
	}
	if s.Evaluate(e, x.Until).Outcome != Allow {
		t.Fatal("stale exception")
	}
	e.KnownBot = true
	if s.Evaluate(e, now).Outcome != Block {
		t.Fatal("bypassed rule")
	}
	e.KnownBot = false
	e.Supply.Chain.Nodes[0].SID = "wrong"
	if s.Evaluate(e, now).Supply.State != Unauthorized {
		t.Fatal("forgery accepted")
	}
	for _, change := range []func(*Exception){
		func(v *Exception) { v.Scope.Property = Ref{6} }, func(v *Exception) { v.Version = 1 }, func(v *Exception) { v.Reason = "free text" }, func(v *Exception) { v.Until = now },
	} {
		r.Version++
		r.Exception = x
		r.Exception.Version = r.Version
		change(&r.Exception)
		if c.Refresh(t.Context(), now) == nil {
			t.Fatal("invalid review accepted")
		}
	}
}

func TestRefreshFailureAndRollback(t *testing.T) {
	e, m := fixture(t)
	r := release(e)
	var failure error
	c := NewSite(e.Scope, host, m.Path, func(context.Context) (Release, error) { return r, failure })
	if c.Refresh(t.Context(), now) != nil || c.Check(e.Scope, e.Supply, r.ExpiresAt).State != Unverified {
		t.Fatal("expiry")
	}
	failure = errors.New("offline")
	if c.Refresh(t.Context(), now) == nil || c.Check(e.Scope, e.Supply, now).State != Unverified {
		t.Fatal("stale fallback")
	}
	failure = nil
	r.Version--
	if c.Refresh(t.Context(), now) == nil {
		t.Fatal("downgrade")
	}
	r.Version += 2
	if c.Refresh(t.Context(), now) != nil || c.Check(e.Scope, e.Supply, now).Version != 4 {
		t.Fatal("recovery")
	}
}

func TestRefreshTimeout(t *testing.T) {
	e, m := fixture(t)
	ch := make(chan struct{})
	defer close(ch)
	c := NewSite(e.Scope, host, m.Path, func(context.Context) (Release, error) { <-ch; return release(e), nil })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if c.Refresh(ctx, now) == nil || c.Refresh(t.Context(), now) == nil || c.Check(e.Scope, e.Supply, now).State != Unverified {
		t.Fatal("timeout failed open")
	}
}

func TestAtomicRefresh(t *testing.T) {
	e, m := fixture(t)
	r := release(e)
	c := NewSite(e.Scope, host, m.Path, func(context.Context) (Release, error) { return r, nil })
	if err := c.Refresh(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				f := c.Check(e.Scope, e.Supply, now)
				consistent := f.Version == 3 && f.State == Authorized || f.Version == 4 && f.State == Unauthorized
				if !consistent {
					t.Error("torn cache")
					return
				}
			}
		})
	}
	r.Version++
	r.Ads = "a.test,3,DIRECT"
	if err := c.Refresh(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
}

func TestMalformedDocuments(t *testing.T) {
	for _, raw := range []string{"", "#empty", strings.Repeat("\n", 257), "evil.net, 1, DIRECT", "a.test,1,OTHER", "a.test,1, DIRECT, extra"} {
		if directAds(raw) != nil {
			t.Fatal("malformed ads accepted")
		}
	}
	for _, raw := range []string{
		`{"sellers":[]}`,
		strings.Replace(records, "PUBLISHER", "UNKNOWN", 1),
		`{"sellers":[{"seller_id":"1","seller_type":"BOTH"},{"seller_id":"1","seller_type":"BOTH"}]}`,
		`{"sellers":[{"seller_id":"1","seller_type":"BOTH","extra":true}]}`,
	} {
		if sellerRoles(raw) != nil {
			t.Fatal("malformed seller record accepted")
		}
	}
}

func TestInvalidSite(t *testing.T) {
	e, m := fixture(t)
	load := func(context.Context) (Release, error) { return release(e), nil }
	for _, c := range []*Site{
		NewSite(e.Scope, host, make([]schain.Node, 17), load),
		NewSite(e.Scope, host, m.Path, nil),
		NewSite(e.Scope, host, []schain.Node{{ASI: "external.net", SID: "1"}}, load),
	} {
		if c.Refresh(t.Context(), now) == nil {
			t.Fatal("invalid configuration")
		}
	}
}
