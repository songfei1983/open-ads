package securehttp

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestRotationTrustAndIdentityBoundaries(t *testing.T) {
	oldCA, oldPEM, _ := certificate(t, nil, nil, "spiffe://sandbox/old-ca")
	newCA, newPEM, _ := certificate(t, nil, nil, "spiffe://sandbox/new-ca")
	oldClient, _, _ := certificate(t, oldCA.Leaf, oldCA.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/operator")
	newClient, _, _ := certificate(t, newCA.Leaf, newCA.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/operator")
	expired := func(c *x509.Certificate) {
		c.NotBefore = time.Now().Add(-48 * time.Hour)
		c.NotAfter = time.Now().Add(-24 * time.Hour)
	}
	expiredClient, _, _ := certificateTemplate(t, newCA.Leaf, newCA.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/operator", expired)
	wrongURI, _, _ := certificate(t, newCA.Leaf, newCA.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/operator-extra")
	multipleURI, _, _ := certificateTemplate(t, newCA.Leaf, newCA.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/operator", func(c *x509.Certificate) {
		extra, err := url.Parse("spiffe://sandbox/rogue")
		if err != nil {
			t.Fatal(err)
		}
		c.URIs = append(c.URIs, extra)
	})
	_, oldServer, oldKey := certificate(t, oldCA.Leaf, oldCA.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/dmp")
	_, newServer, newKey := certificate(t, newCA.Leaf, newCA.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/dmp")
	_, expiredServer, expiredKey := certificateTemplate(t, newCA.Leaf, newCA.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/dmp", expired)
	_, wrongSAN, wrongSANKey := certificateTemplate(t, newCA.Leaf, newCA.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/dmp", func(c *x509.Certificate) { c.DNSNames = []string{"other.invalid"} })
	both := append(append([]byte{}, oldPEM...), newPEM...)
	stages := []struct {
		name             string
		cert, key, trust []byte
		cases            []requestCase
	}{
		{"old-only", oldServer, oldKey, oldPEM, []requestCase{{"old accepted", oldClient, oldPEM, true}, {"new rejected", newClient, both, false}}},
		{"overlap-old-server", oldServer, oldKey, both, []requestCase{{"old accepted", oldClient, both, true}, {"new accepted", newClient, both, true}, {"new-only client refuses old server", newClient, newPEM, false}, {"expired client rejected", expiredClient, both, false}, {"URI prefix rejected", wrongURI, both, false}, {"multiple URIs rejected", multipleURI, both, false}}},
		{"overlap-new-server", newServer, newKey, both, []requestCase{{"old accepted", oldClient, both, true}, {"new accepted", newClient, both, true}, {"old-only client refuses new server", oldClient, oldPEM, false}}},
		{"new-only", newServer, newKey, newPEM, []requestCase{{"old rejected", oldClient, both, false}, {"new accepted", newClient, newPEM, true}, {"expired rejected", expiredClient, newPEM, false}, {"URI prefix rejected", wrongURI, newPEM, false}, {"multiple URIs rejected", multipleURI, newPEM, false}}},
		{"expired-server", expiredServer, expiredKey, newPEM, []requestCase{{"valid client refuses expired server", newClient, newPEM, false}}},
		{"wrong-server-SAN", wrongSAN, wrongSANKey, newPEM, []requestCase{{"valid client refuses wrong SAN", newClient, newPEM, false}}},
	}
	for _, stage := range stages {
		t.Run(stage.name, func(t *testing.T) {
			_, server := workloadServer(t, stage.trust, stage.cert, stage.key, "spiffe://sandbox/operator")
			for _, tc := range stage.cases {
				t.Run(tc.name, func(t *testing.T) {
					checkHandshake(t, server.URL, tc)
				})
			}
		})
	}
}

type requestCase struct {
	name  string
	pair  tls.Certificate
	roots []byte
	ok    bool
}

func checkHandshake(t *testing.T, url string, tc requestCase) {
	t.Helper()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(tc.roots) {
		t.Fatal("invalid trust fixture")
	}
	transport := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: "localhost", Certificates: []tls.Certificate{tc.pair}}}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport, Timeout: time.Second}).Do(testRequest(t, http.MethodGet, url))
	if err == nil {
		if closeErr := response.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}
	if tc.ok && (err != nil || response.StatusCode != http.StatusNoContent) {
		t.Fatalf("authorized handshake failed: %v", err)
	}
	if !tc.ok && err == nil {
		t.Fatal("forbidden certificate or identity reached HTTP")
	}
}
