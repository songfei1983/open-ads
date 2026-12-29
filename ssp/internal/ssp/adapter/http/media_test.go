//go:build measurementlive && medialive

package http_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/measurementtest"
	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/identity/schain"
	adapter "github.com/songfei1983/open-ads/ssp/internal/ssp/adapter/http"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

func TestSignedMediaFlow(t *testing.T) {
	if os.Getenv("MEDIA_CHILD") != "yes" {
		t.Fatal("isolated runner required")
	}
	var setup struct {
		URL                string
		Root, Client, Seed []byte
	}
	if err := json.NewDecoder(os.Stdin).Decode(&setup); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(setup.URL)
	if err != nil || u.Hostname() != "127.0.0.1" {
		t.Fatal("invalid endpoint")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	root, err := x509.ParseCertificate(setup.Root)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{setup.Client}, PrivateKey: ed25519.NewKeyFromSeed(setup.Seed)}
	logs := new(bytes.Buffer)
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	key := strings.Repeat("k", 32)
	received := make(chan schain.Report, 8)
	statuses := make(chan int, 8)
	bidder := measurementtest.Bidder(logger, key, "", func(r schain.Report) { received <- r })
	dsp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { bidder.ServeHTTP(observedResponse{w, statuses}, r) }))
	defer dsp.Close()
	digest := sha256Hex([]byte("synthetic"))
	activateTestManifest(t, dsp.URL, snapshot.Creative{ID: testCreative, AssetRef: "as:" + testTenant + ":" + digest, AssetSHA256: digest, Width: 728, Height: 90, MIMEType: "image/png", LandingURLHost: "publisher.test", LandingURL: "https://publisher.test/landing", Status: snapshot.StatusActive, Version: 1})
	cfg := &config.Config{ServiceName: "ssp", AuctionTimeout: 3 * time.Second, DSPTimeout: 100 * time.Millisecond, AllowPrivateCallbacks: true, RequireSupplySignature: true, RequestSignatureTTL: time.Minute, DSPBidSigningSecret: key}
	srv := adapter.NewServer(cfg, logger)
	binding := sha256Hex([]byte("synthetic-media/v1\x00" + testSupply + "\x00" + signedSupplyBody))
	ts := httptest.NewServer(srv.SyntheticMedia(testSupply, testDSP, dsp.URL+"/openrtb2/bid", binding, port, root, cert))
	h := &harness{ts: ts}
	unsigned := signedSupplyRequest(t, h, signedSupplyBody)
	unsigned.Header.Del(requestauth.HeaderSignature)
	checkStatus(t, unsigned, 401)
	for _, body := range mediaBodies() {
		checkStatus(t, signedSupplyRequest(t, h, body), 200)
		verifyReceipt(t, received, statuses, 200, "")
	}
	ts.Close()
	dsp.Close()
	checkMediaLogs(t, logs.String(), binding)
}

func mediaBodies() []string {
	bodies := make([]string, 0, 9)
	bodies = append(bodies, strings.Replace(signedSupplyBody, "rtb-signed-1", "other", 1), strings.TrimSuffix(signedSupplyBody, "}")+`,"user":{"id":"secret"}}`)
	for _, purpose := range []string{"frequency", "measurement", "attribution", "training", "export"} {
		bodies = append(bodies, strings.TrimSuffix(signedSupplyBody, "}")+`,"ext":{"purpose":"`+purpose+`","receipt":"receipt-canary"},"device":{"ip":"192.0.2.7"},"user":{"id":"secret@example.test","ext":{"consent":"consent-canary"}}}`)
	}
	return append(bodies, signedSupplyBody, signedSupplyBody)
}

func checkMediaLogs(t *testing.T, logs, binding string) {
	t.Helper()
	if strings.Count(logs, "route=/openrtb2/auction") != 10 || strings.Count(logs, "path=/openrtb2/bid") != 9 {
		t.Fatal("missing access logs")
	}
	for _, marker := range []string{"secret", binding, "synthetic-sports", "receipt-canary", "consent-canary", "192.0.2.7"} {
		if strings.Contains(logs, marker) {
			t.Fatal("sensitive media log")
		}
	}
}
