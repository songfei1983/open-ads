//go:build measurementlive && medialive && consentlive && qualitylive

package http_test

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/identity/schain"
	q "github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
)

// Publish once and discard the writer. Rotate the entire reader with its metadata.
func brandReader(t *testing.T, c q.Classification, p q.Suitability) func(string, q.Finding) identity.BrandFrame {
	put, read := q.BrandSlot(c.Key, p)
	if !put(c) {
		t.Fatal("publication")
	}
	return func(id string, f q.Finding) identity.BrandFrame {
		now := time.Now().UTC()
		var auction [16]byte
		n, err := hex.Decode(auction[:], []byte(id))
		result := read(c.Key, p.Advertiser, now)
		if err != nil || n != 16 || f.State != q.Authorized || f.Scope != c.Key.Scope || f.Exception != (q.Exception{}) || !now.Before(f.ExpiresAt) || result == q.Unknown {
			return identity.BrandFrame{}
		}
		until := c.Until
		if f.ExpiresAt.Before(until) {
			until = f.ExpiresAt
		}
		return identity.BrandFrame{Tenant: p.Tenant, Auction: auction, Imp: [16]byte{15: 1}, Property: f.Scope.Property, Advertiser: p.Advertiser, Content: c.Key.Version, Classification: c.Revision, Supply: f.Version, Policy: p.Version, Until: until, Outcome: string(result)}
	}
}

func signedFrames(t *testing.T, until time.Time) [2]identity.BrandFrame {
	dsp := startBidder(t, permitted)
	defer dsp.finish(t)
	at := time.Now().UTC()
	scope := q.Scope{Tenant: trustedRef(t, testTenant), Property: trustedRef(t, testProperty)}
	path, release := sellerManifest(scope, at)
	cache := q.NewSite(scope, release.Host, path, func(context.Context) (q.Release, error) { return release, nil })
	if err := cache.Refresh(t.Context(), at); err != nil {
		t.Fatal(err)
	}
	c := q.Classification{Key: q.ContentKey{Scope: scope, Host: release.Host, Version: 1}, Taxonomy: "3.0", Category: "1", Risk: q.Moderate, Revision: 2, From: at, Until: until}
	p := q.Suitability{Tenant: scope.Tenant, Advertiser: q.Ref{3}, Version: 3, AllowedHost: release.Host, MaxRisk: q.Low}
	a := brandReader(t, c, p)
	p.Advertiser = q.Ref{4}
	p.MaxRisk = q.Moderate
	b := brandReader(t, c, p)
	seen := make(chan [2]identity.BrandFrame, 8)
	var logs strings.Builder
	h := shadowServer(t, dsp, &logs, nil, func(id string, r schain.Report) {
		f := cache.Check(scope, r, time.Now().UTC())
		pair := [2]identity.BrandFrame{a(id, f), b(id, f)}
		if pair[0].Outcome != "" {
			seen <- pair
		}
	})
	body := strings.TrimSuffix(signedSupplyBody, "}") + `,"ext":{"outcome":"allow","evidence":"private-evidence","actor":"private-actor","ticket":"private-ticket","label":"private-label"},"source":{"schain":` + permitted + "}}"
	bad := signedSupplyRequest(t, h, body)
	bad.Header.Del(requestauth.HeaderSignature)
	checkStatus(t, bad, 401)
	checkStatus(t, signedSupplyRequest(t, h, strings.Replace(body, "publisher.test", "other.test", 1)), 403)
	verifyReceipt(t, dsp, 403, "")
	for _, raw := range []string{signedSupplyBody, strings.Replace(body, `"two"`, `"other"`, 1)} {
		checkStatus(t, signedSupplyRequest(t, h, raw), 200)
		verifyReceipt(t, dsp, 200, "")
	}
	if len(seen) != 0 {
		t.Fatal("untrusted supply")
	}
	req := signedSupplyRequest(t, h, body)
	checkStatus(t, req, 200)
	id := verifyReceipt(t, dsp, 200, permitted)
	if len(seen) != 1 {
		t.Fatal("missing auction observation")
	}
	pair := <-seen
	if hex.EncodeToString(pair[0].Auction[:]) != id || pair[1].Auction != pair[0].Auction || pair[0].Outcome != "review" || pair[1].Outcome != "allow" {
		t.Fatal("auction or policy mismatch")
	}
	replay := signedSupplyRequest(t, h, body)
	replay.Header = req.Header.Clone()
	checkStatus(t, replay, 401)
	verifyReceipt(t, dsp, 401, "")
	if len(seen) != 0 {
		t.Fatal("replay")
	}
	h.ts.Close()
	checkBrandLogs(t, logs.String(), dsp.finish(t), pair[0].Digest())
	return pair
}

func TestSignedBrandMedia(t *testing.T) {
	if os.Getenv("MEDIA_CHILD") != "yes" {
		t.Fatal("isolated runner required")
	}
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	var until time.Time
	if in.Decode(&until) != nil {
		t.Fatal("deadline")
	}
	pair := signedFrames(t, until)
	if out.Encode(pair[0].Auction) != nil {
		t.Fatal("auction IPC")
	}
	post := brandPoster(t, in)
	syncPhase := func(phase string) {
		var ack string
		if out.Encode(phase) != nil || in.Decode(&ack) != nil || ack != phase {
			t.Fatal("phase")
		}
	}
	post(pair[0], 403)
	syncPhase("authorize")
	post(pair[1], 403)
	wrong := pair[0]
	wrong.Classification++
	post(wrong, 403)
	post(pair[0], 204)
	post(pair[0], 403)
	syncPhase("withdraw")
	post(pair[0], 403)
}

func brandPoster(t *testing.T, in *json.Decoder) func(identity.BrandFrame, int) {
	var cfg struct {
		URL                string
		Root, Client, Seed []byte
	}
	if in.Decode(&cfg) != nil {
		t.Fatal("setup")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() != "127.0.0.1" {
		t.Fatal("endpoint")
	}
	root, err := x509.ParseCertificate(cfg.Root)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	cert := tls.Certificate{Certificate: [][]byte{cfg.Client}, PrivateKey: ed25519.NewKeyFromSeed(cfg.Seed)}
	cl := http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{cert}}}}
	t.Cleanup(cl.CloseIdleConnections)
	post := func(f identity.BrandFrame, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "POST", cfg.URL+"/brand", strings.NewReader(f.Digest()))
		if err != nil {
			t.Fatal(err)
		}
		res, err := cl.Do(req)
		if err != nil {
			t.Fatal("transport")
		}
		defer func() {
			if err := res.Body.Close(); err != nil {
				t.Error(err)
			}
		}()
		body, err := io.ReadAll(io.LimitReader(res.Body, 1))
		if err != nil || len(body) != 0 || res.StatusCode != want {
			t.Fatalf("status %d want %d", res.StatusCode, want)
		}
	}
	return post
}

func checkBrandLogs(t *testing.T, ssp, dsp, digest string) {
	if !strings.Contains(ssp, "route=/openrtb2/auction") || !strings.Contains(dsp, "path=/openrtb2/bid") {
		t.Fatal("missing transport logs")
	}
	for _, marker := range []string{"private-", digest, "review"} {
		if strings.Contains(ssp+dsp, marker) {
			t.Fatal("brand log leak")
		}
	}
}
