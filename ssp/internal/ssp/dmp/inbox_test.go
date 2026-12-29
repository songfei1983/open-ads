//go:build consentlive

package dmp

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestSSPInbox(t *testing.T) {
	var cfg struct {
		Client, Server, Key []byte
		Ticket              string
		Drop                bool
	}
	if os.Getenv("SSP_SQL") == "" {
		// A standalone package run has no trusted channel. Even the expected
		// path cannot reach storage without an authenticated transport.
		id := strings.Repeat("a", 64)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/internal/v1/synthetic-lookup/"+id, nil)
		w := httptest.NewRecorder()
		SyntheticInbox(nil, id).ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatal("plaintext accepted")
		}
		return
	}
	if err := json.NewDecoder(os.Stdin).Decode(&cfg); err != nil {
		t.Fatal(err)
	}
	db := openInbox(t)
	client, err := x509.ParseCertificate(cfg.Client)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(client)
	accept := SyntheticInbox(db, cfg.Ticket)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cfg.Drop && r.Method == http.MethodPost {
			accept.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
		accept.ServeHTTP(w, r)
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, Certificates: []tls.Certificate{{Certificate: [][]byte{cfg.Server}, PrivateKey: ed25519.NewKeyFromSeed(cfg.Key)}}}
	srv.Config.ErrorLog = log.New(transportErrors{}, "", 0)
	srv.StartTLS()
	defer srv.Close()
	if err := json.NewEncoder(os.Stdout).Encode(srv.Listener.Addr().(*net.TCPAddr).Port); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
}

func openInbox(t *testing.T) *sql.DB {
	t.Helper()
	cfg := mysql.NewConfig()
	cfg.Net, cfg.Addr = "tcp", os.Getenv("SSP_SQL")
	cfg.User, cfg.Passwd, cfg.DBName = "inbox", os.Getenv("SSP_PASSWORD"), "inbox"
	if !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || cfg.Passwd == "" || os.Getenv("CONSENT_PASSWORD") != "" {
		t.Fatal("isolation required")
	}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestLookupLabels(t *testing.T) {
	const good = `{"segments":[{"id":"synthetic-sports"}]}`
	for _, body := range []string{good, good + " ", `{"segments":[{"id":"other"}]}`, `{"user":{}}`} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if matchLookup(r) != (body == good) {
			t.Fatal("label validation")
		}
	}
}

// net/http includes the peer address in handshake errors. Emit only a category.
type transportErrors struct{}

func (transportErrors) Write(p []byte) (int, error) {
	_, err := os.Stderr.WriteString("synthetic_transport_error\n")
	return len(p), err
}
