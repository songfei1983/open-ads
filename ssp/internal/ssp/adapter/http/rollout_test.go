//go:build qualitylive && measurementlive

package http_test

import (
	"context"
	"crypto/sha256"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/schain"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
)

func TestSignedTrial(t *testing.T) {
	for _, mode := range []string{"off", "shadow"} {
		t.Run(mode, func(t *testing.T) { runTrial(t, mode == "shadow") })
	}
}

func runTrial(t *testing.T, enabled bool) {
	t.Helper()
	dsp := startBidder(t, permitted)
	defer dsp.finish(t)
	scope := quality.Scope{Tenant: trustedRef(t, testTenant), Property: trustedRef(t, testProperty)}
	at := time.Now().UTC()
	path, release := sellerManifest(scope, at)
	cache := quality.NewSite(scope, release.Host, path, func(context.Context) (quality.Release, error) { return release, nil })
	if err := cache.Refresh(t.Context(), at); err != nil {
		t.Fatal(err)
	}
	trial := quality.NewTrial(scope, quality.Shadow{Version: 1, Supply: cache}, quality.Shadow{Version: 2, Supply: cache}, at, release.ExpiresAt)
	seen := make(chan quality.Decision, 32)
	var observe func(string, schain.Report)
	if enabled {
		observe = func(id string, r schain.Report) {
			now := time.Now().UTC()
			seen <- trial.Observe(quality.Event{Scope: scope, EventRef: auctionRef(id), Evidence: release.Evidence, ObservedAt: now, Status: "accepted", Supply: r}, now)
		}
	}
	h := shadowServer(t, dsp, io.Discard, nil, observe)
	body := strings.TrimSuffix(signedSupplyBody, "}") + `,"source":{"schain":` + permitted + "}}"
	times := make([]time.Duration, 20)
	start := time.Now()
	for i := range times {
		time.Sleep(time.Until(start.Add(time.Duration(i) * 100 * time.Millisecond)))
		raw, want := body, permitted
		if i%2 == 1 {
			raw, want = strings.Replace(body, `"two"`, `"other"`, 1), ""
		}
		req := signedSupplyRequest(t, h, raw)
		before := time.Now()
		checkStatus(t, req, 200)
		times[i] = time.Since(before)
		id := verifyReceipt(t, dsp, 200, want)
		if enabled {
			checkObserved(t, seen, id, 2, want)
		}
	}
	elapsed := time.Since(start)
	slices.Sort(times)
	t.Logf("20 HTTP 200, 20 DSP receipts, span=%v p50=%v p95=%v max=%v", elapsed, times[9], times[18], times[19])
	if enabled {
		checkRollback(t, h, dsp, body, scope, trial, seen)
	}
}

func auctionRef(id string) quality.Ref {
	digest := sha256.Sum256([]byte(id))
	return quality.Ref(digest[:16])
}

func checkObserved(t *testing.T, ch chan quality.Decision, id string, version uint64, want string) {
	t.Helper()
	outcome := quality.Allow
	if want == "" {
		outcome = quality.Review
	}
	select {
	case got := <-ch:
		if id == "" || got.EventRef != auctionRef(id) || got.Version != version || got.Outcome != outcome {
			t.Fatalf("observation mismatch version=%d reason=%s", got.Version, got.Reason)
		}
	default:
		t.Fatal("no observation")
	}
}

func checkRollback(t *testing.T, h *harness, dsp *bidderProcess, body string, scope quality.Scope, trial *quality.Trial, ch chan quality.Decision) {
	t.Helper()
	for _, version := range []uint64{2, 1} {
		if version == 1 && !trial.Withdraw(scope, 2) {
			t.Fatal("rollback")
		}
		req := signedSupplyRequest(t, h, body)
		checkStatus(t, req, 200)
		checkObserved(t, ch, verifyReceipt(t, dsp, 200, permitted), version, permitted)
		replay := signedSupplyRequest(t, h, body)
		replay.Header = req.Header.Clone()
		checkStatus(t, replay, 401)
		checkStatus(t, signedSupplyRequest(t, h, strings.Replace(body, "publisher.test", "other.test", 1)), 403)
		verifyReceipt(t, dsp, 403, "")
		if len(ch) != 0 {
			t.Fatal("denied request observed")
		}
	}
	a, b := trial.Counts()
	t.Logf("v1=%+v v2=%+v", a, b)
	if a != (quality.TrialCounts{Seen: 1}) || b != (quality.TrialCounts{Seen: 21, GIVT: 10, Suspected: 10, Review: 10}) {
		t.Fatal("counts")
	}
}
