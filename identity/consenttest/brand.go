//go:build qualitylive && consentlive

package consenttest

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

// BrandPoster uses a pinned private test transport to submit only the frame commitment.
func BrandPoster(t *testing.T, in *json.Decoder) func(identity.BrandFrame, int) {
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
