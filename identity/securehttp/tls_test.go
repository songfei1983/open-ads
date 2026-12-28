package securehttp

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func certificate(t *testing.T, ca *x509.Certificate, key ed25519.PrivateKey, uri string) (tls.Certificate, []byte, []byte) {
	t.Helper()
	return certificateTemplate(t, ca, key, uri, nil)
}

func certificateTemplate(t *testing.T, ca *x509.Certificate, key ed25519.PrivateKey, uri string, alter func(*x509.Certificate)) (tls.Certificate, []byte, []byte) {
	t.Helper()
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		t.Fatal(err)
	}
	identity, err := url.Parse(uri)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "workload"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"localhost"}, URIs: []*url.URL{identity}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
	if ca == nil {
		leaf.IsCA = true
		leaf.BasicConstraintsValid = true
		leaf.KeyUsage |= x509.KeyUsageCertSign
		ca = leaf
		key = private
	}
	if alter != nil {
		alter(leaf)
	}
	raw, err := x509.CreateCertificate(rand.Reader, leaf, ca, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	encoded := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})
	secret, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	privatePEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret})
	pair, err := tls.X509KeyPair(encoded, privatePEM)
	if err != nil {
		t.Fatal(err)
	}
	pair.Leaf, err = x509.ParseCertificate(raw)
	if err != nil {
		t.Fatal(err)
	}
	return pair, encoded, privatePEM
}

func TestWorkloadMTLS(t *testing.T) {
	ca, caPEM, _ := certificate(t, nil, nil, "spiffe://sandbox/ca")
	_, serverPEM, serverKey := certificate(t, ca.Leaf, ca.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/dmp")
	client, _, _ := certificate(t, ca.Leaf, ca.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/ssp")
	wrongRole, _, _ := certificate(t, ca.Leaf, ca.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/unknown")
	foreignCA, _, _ := certificate(t, nil, nil, "spiffe://other/ca")
	wrongCA, _, _ := certificate(t, foreignCA.Leaf, foreignCA.PrivateKey.(ed25519.PrivateKey), "spiffe://sandbox/ssp")
	config, server := workloadServer(t, caPEM, serverPEM, serverKey, "spiffe://sandbox/ssp")
	for _, tc := range []struct {
		name       string
		cert       *tls.Certificate
		serverName string
		maximum    uint16
		ok         bool
	}{
		{name: "trusted", cert: &client, serverName: "localhost", ok: true},
		{name: "missing client", serverName: "localhost"},
		{name: "wrong role", cert: &wrongRole, serverName: "localhost"},
		{name: "wrong CA", cert: &wrongCA, serverName: "localhost"},
		{name: "wrong server SAN", cert: &client, serverName: "wrong.invalid"},
		{name: "TLS12", cert: &client, serverName: "localhost", maximum: tls.VersionTLS12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Client()
			cfg.ServerName = tc.serverName
			cfg.Certificates = nil
			cfg.MaxVersion = tc.maximum
			if tc.cert != nil {
				cfg.Certificates = []tls.Certificate{*tc.cert}
			}
			transport := &http.Transport{TLSClientConfig: cfg}
			defer transport.CloseIdleConnections()
			response, err := (&http.Client{Transport: transport, Timeout: time.Second}).Do(testRequest(t, http.MethodGet, server.URL))
			if err == nil {
				if err := response.Body.Close(); err != nil {
					t.Error(err)
				}
			}
			if tc.ok && (err != nil || response.StatusCode != 204) {
				t.Fatalf("trusted request: %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatal("unauthorized TLS connection succeeded")
			}
		})
	}
}
func TestTLSConfigurationFailsClosed(t *testing.T) {
	for _, name := range []string{"OPENADS_TLS_CERT_FILE", "OPENADS_TLS_KEY_FILE", "OPENADS_TLS_CA_FILE", "OPENADS_TLS_ALLOWED_PEERS", "OPENADS_DEPLOYMENT_PROFILE"} {
		t.Setenv(name, "")
	}
	if cfg, err := Load(true); err != nil || cfg != nil {
		t.Fatal("local default changed")
	}
	t.Setenv("OPENADS_TLS_CERT_FILE", "missing")
	if _, err := Load(true); err == nil {
		t.Fatal("partial TLS accepted")
	}
	t.Setenv("OPENADS_TLS_CERT_FILE", "")
	t.Setenv("OPENADS_DEPLOYMENT_PROFILE", "shared")
	if _, err := Load(true); err == nil {
		t.Fatal("shared HTTP fallback accepted")
	}
}

type countingTransport struct{ calls int }

func (t *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	t.calls++
	return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
}
func TestHTTPSGuardRejectsPublishedAndPersistedPlaintextTargets(t *testing.T) {
	transport := &countingTransport{}
	guarded := HTTPSOnly(transport, true)
	for _, path := range []string{"/openrtb2/bid", "/rtb/v1/billable/123", "/notice/win"} {
		if err := checkRoundTrip(t, guarded, "http://127.0.0.1"+path); err == nil {
			t.Fatal("plaintext sent")
		}
	}
	if transport.calls != 0 {
		t.Fatal("plaintext reached network transport")
	}
	if err := checkRoundTrip(t, guarded, "https://localhost/openrtb2/bid"); err != nil || transport.calls != 1 {
		t.Fatal("HTTPS guard blocked TLS")
	}
}

func TestWorkloadTransportNegotiatesHTTP2(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.ForceAttemptHTTP2 = false
	client := &http.Client{Transport: HTTPSOnly(transport, true), Timeout: time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Do(testRequest(t, http.MethodGet, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	if response.ProtoMajor != 2 {
		t.Fatalf("negotiated %s, want HTTP/2", response.Proto)
	}
}

func workloadServer(t *testing.T, caPEM, serverPEM, serverKey []byte, peer string) (*Config, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	for name, data := range map[string][]byte{"ca": caPEM, "cert": serverPEM, "key": serverKey} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("OPENADS_TLS_CA_FILE", filepath.Join(dir, "ca"))
	t.Setenv("OPENADS_TLS_CERT_FILE", filepath.Join(dir, "cert"))
	t.Setenv("OPENADS_TLS_KEY_FILE", filepath.Join(dir, "key"))
	t.Setenv("OPENADS_TLS_ALLOWED_PEERS", peer)
	config, err := Load(true)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	server.TLS = config.Server()
	server.StartTLS()
	t.Cleanup(server.Close)

	return config, server
}
func testRequest(t *testing.T, method, url string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}
func checkRoundTrip(t *testing.T, tr http.RoundTripper, url string) error {
	t.Helper()
	response, err := tr.RoundTrip(testRequest(t, http.MethodPost, url))
	if response != nil {
		if closeErr := response.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}
	return err
}

func TestLocalProfileTransportSelection(t *testing.T) {
	for _, key := range []string{"OPENADS_TLS_CERT_FILE", "OPENADS_TLS_KEY_FILE", "OPENADS_TLS_CA_FILE", "OPENADS_TLS_ALLOWED_PEERS", "OPENADS_DEPLOYMENT_PROFILE"} {
		t.Setenv(key, "")
	}
	cfg, err := Load(true)
	if err != nil || cfg != nil || cfg.Client() != nil || cfg.Server() != nil {
		t.Fatalf("local configuration: %+v %v", cfg, err)
	}
	transport := &http.Transport{}
	if HTTPSOnly(transport, false) != transport || transport.ForceAttemptHTTP2 {
		t.Fatal("local transport was changed")
	}
	if HTTPSOnly(transport, true) == transport || !transport.ForceAttemptHTTP2 {
		t.Fatal("shared transport missing HTTPS enforcement or HTTP/2")
	}
}
