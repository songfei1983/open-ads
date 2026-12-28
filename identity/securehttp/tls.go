// Package securehttp configures optional workload mTLS without changing HTTP
// routing, outbound address guards or existing request deadlines.
package securehttp

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// Config contains independently cloned server and client configurations.
type Config struct{ server, client *tls.Config }

// Load reads the workload certificate, private CA and exact peer URI allowlist.
// Empty configuration keeps local development HTTP; partial configuration fails.
func Load(server bool) (*Config, error) {
	certFile, keyFile, caFile := os.Getenv("OPENADS_TLS_CERT_FILE"), os.Getenv("OPENADS_TLS_KEY_FILE"), os.Getenv("OPENADS_TLS_CA_FILE")
	peers := os.Getenv("OPENADS_TLS_ALLOWED_PEERS")
	if certFile == "" && keyFile == "" && caFile == "" && peers == "" {
		if os.Getenv("OPENADS_DEPLOYMENT_PROFILE") == "shared" {
			return nil, fmt.Errorf("shared profile requires workload mTLS")
		}
		return nil, nil
	}
	if certFile == "" || keyFile == "" || caFile == "" {
		return nil, fmt.Errorf("all workload TLS files are required")
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load workload key pair: %w", err)
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read workload CA: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("workload CA contains no certificates")
	}
	cfg := &Config{client: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{cert}}}
	if server {
		allowed, err := allowedPeers(peers)
		if err != nil {
			return nil, err
		}
		cfg.server = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, ClientCAs: roots, ClientAuth: tls.RequireAndVerifyClientCert,
			VerifyConnection: verifyPeer(allowed)}
	}
	return cfg, nil
}

// Client returns a clone so callers may safely configure their own transport.
func (c *Config) Client() *tls.Config {
	if c == nil {
		return nil
	}
	return c.client.Clone()
}

// Server returns the server configuration, or nil for local HTTP.
func (c *Config) Server() *tls.Config {
	if c == nil || c.server == nil {
		return nil
	}
	return c.server.Clone()
}

// Serve preserves http.Server shutdown semantics for both HTTP and mTLS.
func Serve(server *http.Server) error {
	if server.TLSConfig != nil {
		return server.ListenAndServeTLS("", "")
	}
	return server.ListenAndServe()
}

// HTTPSOnly rejects plaintext targets from published configuration or stored
// callbacks too; TLSClientConfig alone does not prevent an HTTP request.
func HTTPSOnly(transport http.RoundTripper, enabled bool) http.RoundTripper {
	if !enabled {
		return transport
	}
	if clientTransport, ok := transport.(*http.Transport); ok {
		clientTransport.ForceAttemptHTTP2 = true
	}
	return httpsTransport{transport}
}

type httpsTransport struct{ http.RoundTripper }

func (t httpsTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL == nil || request.URL.Scheme != "https" {
		return nil, fmt.Errorf("workload transport requires HTTPS")
	}
	return t.RoundTripper.RoundTrip(request)
}

func (t httpsTransport) CloseIdleConnections() {
	if transport, ok := t.RoundTripper.(interface{ CloseIdleConnections() }); ok {
		transport.CloseIdleConnections()
	}
}

func allowedPeers(peers string) (map[string]bool, error) {
	allowed := map[string]bool{}
	for raw := range strings.SplitSeq(peers, ",") {
		value := strings.TrimSpace(raw)
		uri, err := url.Parse(value)
		if err != nil || uri.Scheme != "spiffe" || uri.Host == "" || uri.Path == "" || uri.RawQuery != "" || uri.Fragment != "" || uri.User != nil {
			return nil, fmt.Errorf("exact SPIFFE peer URIs are required")
		}
		allowed[value] = true
	}
	return allowed, nil
}

func verifyPeer(allowed map[string]bool) func(tls.ConnectionState) error {
	return func(state tls.ConnectionState) error {
		if len(state.VerifiedChains) == 0 || len(state.VerifiedChains[0]) == 0 {
			return fmt.Errorf("verified workload chain required")
		}
		leaf := state.VerifiedChains[0][0]
		if len(leaf.URIs) != 1 || !allowed[leaf.URIs[0].String()] {
			return fmt.Errorf("workload peer is not allowed")
		}
		return nil
	}
}
