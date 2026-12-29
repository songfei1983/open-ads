//go:build consentlive && reportlive

package consent

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// Single dedicated sink, pinned by the isolated runner. No database, table,
// filter, or resource identifier from the HTTP request reaches the SQL.
type eraseReceiver struct {
	container string
	target    string
	signing   ed25519.PrivateKey
	mu        sync.Mutex
}

func (r *eraseReceiver) query(ctx context.Context, q string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", r.container, "sh", "-c", `clickhouse-client --user probe --password "$CLICKHOUSE_PASSWORD" --multiquery`)
	cmd.Stdin = strings.NewReader(q)
	data, err := cmd.Output()
	return strings.TrimSpace(string(data)), err
}

func (r *eraseReceiver) erase(ctx context.Context, claim string) error {
	// Persist intent before mutation. Ambiguous intent is never retried.
	before, err := r.query(ctx, "SELECT count() FROM erase_journal;SELECT count() FROM metrics;SELECT count() FROM metrics WHERE synthetic=1 AND version=1 AND currency='USD'")
	if err != nil || before != "0\n1\n1" {
		return ErrDenied
	}
	_, err = r.query(ctx, "INSERT INTO erase_journal VALUES ('"+claim+"','started','')")
	if err != nil {
		return err
	}
	_, err = r.query(ctx, "ALTER TABLE metrics DELETE WHERE synthetic=1 AND version=1 AND currency='USD' SETTINGS mutations_sync=2")
	if err != nil {
		return err
	}
	if n, err := r.query(ctx, "SELECT count() FROM metrics"); err != nil || n != "0" {
		return ErrPending
	}
	proof := ed25519.Sign(r.signing, deletionProof(r.target, claim))
	_, err = r.query(ctx, "INSERT INTO erase_journal VALUES ('"+claim+"','deleted','"+hex.EncodeToString(proof)+"')")
	return err
}

var claimFormat = regexp.MustCompile("^[A-Z2-7]{26}$")

func (r *eraseReceiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	claim := req.Header.Get("X-Claim")
	if req.TLS == nil || len(req.TLS.VerifiedChains) == 0 || req.RequestURI != "/erase/"+r.target || !claimFormat.MatchString(claim) {
		w.WriteHeader(403)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch req.Method {
	case http.MethodPost:
		if err := r.erase(req.Context(), claim); err != nil {
			w.WriteHeader(503)
			return
		}
		panic(http.ErrAbortHandler) // committed; force receipt-only reconciliation
	case http.MethodGet:
		sig, err := r.query(req.Context(), "SELECT proof FROM erase_journal WHERE status='deleted' AND claim='"+claim+"'")
		if err != nil || len(sig) != 128 {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("X-Deletion-Proof", sig)
		w.WriteHeader(204)
	default:
		w.WriteHeader(405)
	}
}

type eraseConfig struct {
	Server, Client, Seed []byte
	Container, Target    string
}

func TestIsolatedEraseReceiver(t *testing.T) {
	if os.Getenv("ERASE_CHILD") != "yes" {
		return
	}
	var cfg eraseConfig
	must(t, json.NewDecoder(os.Stdin).Decode(&cfg))
	if !scopeDigest.MatchString(cfg.Container) || cfg.Target != eraseID(fixtureTask()) {
		t.Fatal("untrusted sink")
	}
	info, err := exec.CommandContext(t.Context(), "docker", "inspect", "--format", `{{.HostConfig.NetworkMode}} {{index .Config.Labels "openads.withdrawal"}}`, cfg.Container).Output()
	must(t, err)
	if string(info) != "none isolated-metrics-v1\n" {
		t.Fatal("not an isolated metric sink")
	}
	cert, err := x509.ParseCertificate(cfg.Client)
	must(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	key := ed25519.NewKeyFromSeed(cfg.Seed)
	server := httptest.NewUnstartedServer(&eraseReceiver{container: cfg.Container, target: cfg.Target, signing: key})
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, Certificates: []tls.Certificate{{Certificate: [][]byte{cfg.Server}, PrivateKey: key}}}
	server.StartTLS()
	defer server.Close()
	must(t, json.NewEncoder(os.Stdout).Encode(server.Listener.Addr().(*net.TCPAddr).Port))
	_, err = io.Copy(io.Discard, os.Stdin)
	must(t, err)
}

func startEraser(t *testing.T, a *Synthetic, k TaskKey, server, client tls.Certificate) *Outbound {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 40*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestIsolatedEraseReceiver$")
	cmd.Env = []string{"ERASE_CHILD=yes"}
	for _, name := range []string{"PATH", "HOME", "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG", "TMPDIR"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", name, v))
		}
	}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	t.Cleanup(func() {
		if err := in.Close(); err != nil {
			t.Error(err)
		}
		if _, err := io.Copy(io.Discard, out); err != nil {
			t.Error(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	})
	must(t, json.NewEncoder(in).Encode(eraseConfig{server.Leaf.Raw, client.Leaf.Raw, server.PrivateKey.(ed25519.PrivateKey).Seed(), os.Getenv("REPORT_CH"), eraseID(k)}))
	var port int
	must(t, json.NewDecoder(out).Decode(&port))
	o := a.bind("local-analytics", port, server.Leaf, client)
	o.client.Timeout = 10 * time.Second
	return o
}
