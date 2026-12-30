//go:build measurementlive

package http_test

import (
	"context"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/schain"
	adapter "github.com/songfei1983/open-ads/ssp/internal/ssp/adapter/http"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

func trustedRef(t *testing.T, raw string) (id quality.Ref) {
	t.Helper()
	if n, err := hex.Decode(id[:], []byte(raw)); err != nil || n != len(id) {
		t.Fatal("invalid scope")
	}
	return id
}

func qualityServer(t *testing.T, dsp *bidderProcess, observe func(schain.Report)) *harness {
	t.Helper()
	return shadowServer(t, dsp, io.Discard, observe, nil)
}
func shadowServer(t *testing.T, dsp *bidderProcess, logs io.Writer, observe func(schain.Report), after func(string, schain.Report)) *harness {
	t.Helper()
	digest := sha256Hex([]byte("synthetic"))
	activateTestManifest(t, dsp.URL, snapshot.Creative{ID: testCreative, AssetRef: "as:" + testTenant + ":" + digest, AssetSHA256: digest, Width: 728, Height: 90, MIMEType: "image/png", LandingURLHost: "publisher.test", LandingURL: "https://publisher.test/landing", Status: snapshot.StatusActive, Version: 1})
	cfg := &config.Config{ServiceName: "ssp", AuctionTimeout: 150 * time.Millisecond, DSPTimeout: 100 * time.Millisecond, AllowPrivateCallbacks: true, RequireSupplySignature: true, RequestSignatureTTL: time.Minute, DSPBidSigningSecret: strings.Repeat("k", 32)}
	srv := adapter.NewServer(cfg, slog.New(slog.NewTextHandler(logs, nil)))
	var handler http.Handler
	if after != nil {
		handler = srv.SyntheticAuctionContext(testSupply, testDSP, dsp.URL+"/openrtb2/bid", permitted, after)
	} else {
		handler = srv.SyntheticObservedContext(testSupply, testDSP, dsp.URL+"/openrtb2/bid", permitted, observe)
	}
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return &harness{ts: ts}
}

func TestSignedSellerShadow(t *testing.T) {
	dsp := startBidder(t, permitted)
	defer dsp.finish(t)
	scope := quality.Scope{Tenant: trustedRef(t, testTenant), Property: trustedRef(t, testProperty)}
	at := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	path, release := sellerManifest(scope, at)
	release.Exception = quality.Exception{Scope: scope, Version: 1, Ticket: quality.Ref{2}, Reason: "ownership_review", Until: at.Add(30 * time.Second)}
	var unavailable bool
	cache := quality.NewSite(scope, release.Host, path, func(context.Context) (quality.Release, error) {
		if unavailable {
			return quality.Release{}, context.DeadlineExceeded
		}
		return release, nil
	})
	var offset atomic.Int64
	observations := make(chan quality.Finding, 8)
	h := qualityServer(t, dsp, func(r schain.Report) {
		observations <- cache.Check(scope, r, at.Add(time.Duration(offset.Load())))
		if r.Chain != nil {
			r.Chain.Nodes[0].SID = "observer-change"
		}
	})
	body := strings.TrimSuffix(signedSupplyBody, "}") + `,"source":{"schain":` + permitted + "}}"
	if err := cache.Refresh(t.Context(), release.AsOf); err != nil {
		t.Fatal(err)
	}
	submit := func(raw, forward string, when time.Time, want quality.Trust) *http.Request {
		offset.Store(int64(when.Sub(at)))
		req := signedSupplyRequest(t, h, raw)
		checkStatus(t, req, 200)
		verifyReceipt(t, dsp, 200, forward)
		select {
		case r := <-observations:
			if r.State != want || (want != quality.Unverified && r.Exception != release.Exception) {
				t.Fatal("wrong seller disposition")
			}
		default:
			t.Fatal("no authorized observation")
		}
		return req
	}
	signed := submit(body, permitted, at, quality.Authorized)
	checkQualityDenials(t, h, signed, body, dsp, observations)
	submit(strings.Replace(body, `"two"`, `"other"`, 1), "", at, quality.Unauthorized)
	submit(body, permitted, release.ExpiresAt, quality.Unverified)
	release.Version++
	release.Exception = quality.Exception{}
	release.AsOf = release.ExpiresAt
	release.ExpiresAt = release.AsOf.Add(time.Minute)
	release.Sellers["b.test"] = strings.Replace(release.Sellers["b.test"], "two", "other", 1)
	if err := cache.Refresh(t.Context(), release.AsOf); err != nil {
		t.Fatal(err)
	}
	submit(body, permitted, release.AsOf, quality.Unauthorized)
	unavailable = true
	if cache.Refresh(t.Context(), release.AsOf) == nil {
		t.Fatal("failed refresh accepted")
	}
	submit(body, permitted, release.AsOf, quality.Unverified)
}

func checkQualityDenials(t *testing.T, h *harness, signed *http.Request, body string, dsp *bidderProcess, ch chan quality.Finding) {
	t.Helper()
	replay := signedSupplyRequest(t, h, body)
	replay.Header = signed.Header.Clone()
	checkStatus(t, replay, 401)
	checkStatus(t, signedSupplyRequest(t, h, strings.Replace(body, "publisher.test", "other.test", 1)), 403)
	verifyReceipt(t, dsp, 403, "")
	if len(ch) != 0 {
		t.Fatal("denied request reached observer")
	}
}

func TestSignedBrandShadow(t *testing.T) {
	dsp := startBidder(t, permitted)
	defer dsp.finish(t)
	at := time.Now().UTC()
	key := quality.ContentKey{Scope: quality.Scope{Tenant: trustedRef(t, testTenant), Property: trustedRef(t, testProperty)}, Host: "publisher.test", Version: 1}
	c := quality.Classification{Key: key, Taxonomy: "3.0", Category: "1", Risk: quality.Moderate, Revision: 1, From: at, Until: at.Add(time.Minute)}
	policy := quality.Suitability{Tenant: key.Scope.Tenant, Advertiser: quality.Ref{1}, Version: 1, AllowedHost: key.Host, MaxRisk: quality.Low}
	putA, a := quality.BrandSlot(key, policy)
	policy.Advertiser = quality.Ref{2}
	policy.MaxRisk = quality.Moderate
	putB, b := quality.BrandSlot(key, policy)
	foreign := key
	foreign.Scope.Tenant[0] ^= 1
	var elapsed atomic.Int64
	type result [3]quality.Outcome
	seen := make(chan result, 8)
	h := qualityServer(t, dsp, func(schain.Report) {
		now := at.Add(time.Duration(elapsed.Load()))
		seen <- result{a(key, quality.Ref{1}, now), b(key, quality.Ref{2}, now), b(foreign, quality.Ref{2}, now)}
	})
	body := strings.TrimSuffix(signedSupplyBody, "}") + `,"source":{"schain":` + permitted + "}}"
	submit := func(want result) *http.Request {
		req := signedSupplyRequest(t, h, body)
		checkStatus(t, req, 200)
		verifyReceipt(t, dsp, 200, permitted)
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("%v want %v", got, want)
			}
		default:
			t.Fatal("missing brand observation")
		}
		return req
	}
	missing := result{quality.Unknown, quality.Unknown, quality.Unknown}
	submit(missing)
	if !putA(c) || !putB(c) {
		t.Fatal("publication")
	}
	signed := submit(result{quality.Review, quality.Allow, quality.Unknown})
	replay := signedSupplyRequest(t, h, body)
	replay.Header = signed.Header.Clone()
	checkStatus(t, replay, 401)
	checkStatus(t, signedSupplyRequest(t, h, strings.Replace(body, "publisher.test", "other.test", 1)), 403)
	verifyReceipt(t, dsp, 403, "")
	if len(seen) != 0 {
		t.Fatal("unauthorized observation")
	}
	elapsed.Store(int64(time.Minute))
	submit(missing)
}

func sellerManifest(scope quality.Scope, at time.Time) ([]schain.Node, quality.Release) {
	// Independent trusted path and documents. Never derive the allowlist from a request.
	path := []schain.Node{{ASI: "a.test", SID: "one", HP: 1}, {ASI: "b.test", SID: "two", HP: 0}}
	release := quality.Release{Scope: scope, Host: "publisher.test", Version: 1, Evidence: quality.Ref{1}, AsOf: at, ExpiresAt: at.Add(time.Minute), Ads: "a.test,one,DIRECT", Sellers: map[string]string{
		"a.test": `{"sellers":[{"seller_id":"one","seller_type":"PUBLISHER"}]}`,
		"b.test": `{"sellers":[{"seller_id":"two","seller_type":"INTERMEDIARY"}]}`}}
	return path, release
}
