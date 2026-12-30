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
	digest := sha256Hex([]byte("synthetic"))
	activateTestManifest(t, dsp.URL, snapshot.Creative{ID: testCreative, AssetRef: "as:" + testTenant + ":" + digest, AssetSHA256: digest, Width: 728, Height: 90, MIMEType: "image/png", LandingURLHost: "publisher.test", LandingURL: "https://publisher.test/landing", Status: snapshot.StatusActive, Version: 1})
	cfg := &config.Config{ServiceName: "ssp", AuctionTimeout: 150 * time.Millisecond, DSPTimeout: 100 * time.Millisecond, AllowPrivateCallbacks: true, RequireSupplySignature: true, RequestSignatureTTL: time.Minute, DSPBidSigningSecret: strings.Repeat("k", 32)}
	srv := adapter.NewServer(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts := httptest.NewServer(srv.SyntheticObservedContext(testSupply, testDSP, dsp.URL+"/openrtb2/bid", permitted, observe))
	t.Cleanup(ts.Close)
	return &harness{ts: ts}
}

func TestSignedSellerShadow(t *testing.T) {
	dsp := startBidder(t, permitted)
	defer dsp.finish(t)
	scope := quality.Scope{Tenant: trustedRef(t, testTenant), Property: trustedRef(t, testProperty)}
	at := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	// Independent trusted path and documents. Never derive the allowlist from a request.
	path := []schain.Node{{ASI: "a.test", SID: "one", HP: 1}, {ASI: "b.test", SID: "two", HP: 0}}
	release := quality.Release{Scope: scope, Host: "publisher.test", Version: 1, Evidence: quality.Ref{1}, AsOf: at, ExpiresAt: at.Add(time.Minute), Ads: "a.test,one,DIRECT", Sellers: map[string]string{
		"a.test": `{"sellers":[{"seller_id":"one","seller_type":"PUBLISHER"}]}`,
		"b.test": `{"sellers":[{"seller_id":"two","seller_type":"INTERMEDIARY"}]}`}}
	release.Exception = quality.Exception{Scope: scope, Version: 1, Ticket: quality.Ref{2}, Reason: "ownership_review", Until: at.Add(30 * time.Second)}
	cache := quality.NewSite(scope, release.Host, path, func(context.Context) (quality.Release, error) { return release, nil })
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
