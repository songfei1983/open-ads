package securehttp

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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
	type requestCase struct {
		name  string
		pair  tls.Certificate
		roots []byte
		ok    bool
	}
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
			directory := t.TempDir()
			for name, data := range map[string][]byte{"cert": stage.cert, "key": stage.key, "ca": stage.trust} {
				if err := os.WriteFile(filepath.Join(directory, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("OPENADS_TLS_CERT_FILE", filepath.Join(directory, "cert"))
			t.Setenv("OPENADS_TLS_KEY_FILE", filepath.Join(directory, "key"))
			t.Setenv("OPENADS_TLS_CA_FILE", filepath.Join(directory, "ca"))
			t.Setenv("OPENADS_TLS_ALLOWED_PEERS", "spiffe://sandbox/operator")
			config, err := Load(true)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
			server.TLS = config.Server()
			server.StartTLS()
			defer server.Close()
			for _, tc := range stage.cases {
				t.Run(tc.name, func(t *testing.T) {
					roots := x509.NewCertPool()
					if !roots.AppendCertsFromPEM(tc.roots) {
						t.Fatal("invalid trust fixture")
					}
					transport := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: "localhost", Certificates: []tls.Certificate{tc.pair}}}
					defer transport.CloseIdleConnections()
					response, err := (&http.Client{Transport: transport, Timeout: time.Second}).Get(server.URL)
					if err == nil {
						defer response.Body.Close()
					}
					if tc.ok && (err != nil || response.StatusCode != http.StatusNoContent) {
						t.Fatalf("authorized handshake failed: %v", err)
					}
					if !tc.ok && err == nil {
						t.Fatal("forbidden certificate or identity reached HTTP")
					}
				})
			}
		})
	}
}
