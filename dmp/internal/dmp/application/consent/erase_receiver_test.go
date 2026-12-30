//go:build consentlive && reportlive

package consent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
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
	"testing"
	"time"
)

// Single dedicated sink, pinned by the isolated runner. No database, table,
// filter, or resource identifier from the HTTP request reaches the SQL.
type eraseReceiver struct {
	pairedHash                string
	container                 string
	target                    string
	signing                   ed25519.PrivateKey
	journal                   *sql.DB
	pauseReceipt, loseWitness bool
}

func (r *eraseReceiver) query(ctx context.Context, q string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", r.container, "sh", "-c", `clickhouse-client --user probe --password "$CLICKHOUSE_PASSWORD" --multiquery`)
	cmd.Stdin = strings.NewReader(q)
	data, err := cmd.Output()
	return strings.TrimSpace(string(data)), err
}

// Both table and predicate are fixed by the validated receiver assignment.
func (r *eraseReceiver) selection() (string, string) {
	if r.pairedHash == "" {
		return "metrics", "synthetic=1 AND version=1 AND currency='USD'"
	}
	return "paired_metrics", "receipt_hash='" + r.pairedHash + "' AND toFloat64(ctr)=0.5 AND toFloat64(cpc_usd)=0.002 AND toFloat64(roas)=2.5"
}
func (r *eraseReceiver) empty(ctx context.Context) bool {
	table, _ := r.selection()
	n, err := r.query(ctx, "SELECT count() FROM "+table)
	return err == nil && n == "0"
}
func (r *eraseReceiver) erase(ctx context.Context, claim string) error {
	// Persist intent before mutation. Ambiguous intent is never retried.
	table, filter := r.selection()
	before, err := r.query(ctx, "SELECT count() FROM erase_journal;SELECT count() FROM "+table+";SELECT count() FROM "+table+" WHERE "+filter)
	if err != nil || before != "0\n1\n1" {
		return ErrDenied
	}
	// Independent primaries for target intent and DMP claims. Only the
	// successful INSERT may mutate this single-subject sink.
	if _, err = r.journal.ExecContext(ctx, "INSERT INTO intents(target,claim) VALUES(?,?)", r.target, claim); err != nil {
		return ErrPending
	}
	_, err = r.query(ctx, "INSERT INTO erase_journal VALUES ('"+claim+"','started','')")
	if err != nil {
		return err
	}
	_, err = r.query(ctx, "ALTER TABLE "+table+" DELETE WHERE "+filter+" SETTINGS mutations_sync=2")
	if err != nil {
		return err
	}
	if !r.empty(ctx) {
		return ErrPending
	}
	if r.loseWitness {
		return ErrPending
	}
	proof := ed25519.Sign(r.signing, mutationWitness(r.target, claim))
	_, err = r.query(ctx, "INSERT INTO erase_journal VALUES ('"+claim+"','applied','"+hex.EncodeToString(proof)+"')")
	return err
}

var claimFormat = regexp.MustCompile("^[A-Z2-7]{26}$")

func (r *eraseReceiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	claim := req.Header.Get("X-Claim")
	if req.TLS == nil || len(req.TLS.VerifiedChains) == 0 || req.RequestURI != "/erase/"+r.target || !claimFormat.MatchString(claim) {
		w.WriteHeader(403)
		return
	}
	switch req.Method {
	case http.MethodPost:
		if err := r.erase(req.Context(), claim); err != nil {
			w.WriteHeader(503)
			return
		}
		if r.pauseReceipt {
			panic(http.ErrAbortHandler)
		}
		fallthrough
	case http.MethodGet:
		sig, err := r.receipt(req.Context(), claim)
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
	PairedHash                string
	Server, Client, Seed      []byte
	Container, Target         string
	PauseReceipt, LoseWitness bool
}

func TestIsolatedEraseReceiver(t *testing.T) {
	if os.Getenv("ERASE_CHILD") != "yes" {
		return
	}
	var cfg eraseConfig
	must(t, json.NewDecoder(os.Stdin).Decode(&cfg))
	expected, label := eraseID(fixtureTask()), "none isolated-metrics-v1\n"
	if cfg.PairedHash != "" {
		if !scopeDigest.MatchString(cfg.PairedHash) {
			t.Fatal("invalid receipt hash")
		}
		expected, label = pairedEraseID(fixtureTask(), cfg.PairedHash), "none isolated-paired-v1\n"
	}
	if !scopeDigest.MatchString(cfg.Container) || cfg.Target != expected {
		t.Fatal("untrusted sink")
	}
	info, err := exec.CommandContext(t.Context(), "docker", "inspect", "--format", `{{.HostConfig.NetworkMode}} {{index .Config.Labels "openads.withdrawal"}}`, cfg.Container).Output()
	must(t, err)
	if string(info) != label {
		t.Fatal("not an isolated metric sink")
	}
	cert, err := x509.ParseCertificate(cfg.Client)
	must(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	key := ed25519.NewKeyFromSeed(cfg.Seed)
	server := httptest.NewUnstartedServer(&eraseReceiver{pairedHash: cfg.PairedHash, container: cfg.Container, target: cfg.Target, signing: key, journal: intentDB(t), pauseReceipt: cfg.PauseReceipt, loseWitness: cfg.LoseWitness})
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, Certificates: []tls.Certificate{{Certificate: [][]byte{cfg.Server}, PrivateKey: key}}}
	server.StartTLS()
	defer server.Close()
	must(t, json.NewEncoder(os.Stdout).Encode(server.Listener.Addr().(*net.TCPAddr).Port))
	_, err = io.Copy(io.Discard, os.Stdin)
	must(t, err)
}

func startEraser(t *testing.T, a *Synthetic, k TaskKey, server, client tls.Certificate, pause bool) *Outbound {
	t.Helper()
	return startBoundEraser(t, a, k, server, client, pause, "")
}
func startBoundEraser(t *testing.T, a *Synthetic, k TaskKey, server, client tls.Certificate, pause bool, hash string) *Outbound {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 40*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestIsolatedEraseReceiver$")
	cmd.Env = []string{"ERASE_CHILD=yes", "INTENT_ADDR=" + os.Getenv("INTENT_ADDR"), "INTENT_PASSWORD=" + os.Getenv("INTENT_PASSWORD")}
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
	target := eraseID(k)
	if hash != "" {
		target = pairedEraseID(k, hash)
	}
	must(t, json.NewEncoder(in).Encode(eraseConfig{hash, server.Leaf.Raw, client.Leaf.Raw, server.PrivateKey.(ed25519.PrivateKey).Seed(), os.Getenv("REPORT_CH"), target, pause, os.Getenv("LOSE_WITNESS") == "yes"}))
	var port int
	must(t, json.NewDecoder(out).Decode(&port))
	o := a.bind("local-analytics", port, server.Leaf, client)
	o.client.Timeout = 10 * time.Second
	return o
}

func mutationWitness(target, claim string) []byte {
	return []byte("applied/v1/" + target + "/" + claim)
}

func intentDB(t *testing.T) *sql.DB {
	t.Helper()
	addr, pass := os.Getenv("INTENT_ADDR"), os.Getenv("INTENT_PASSWORD")
	if !strings.HasPrefix(addr, "127.0.0.1:") || len(pass) != 48 {
		t.Fatal("isolated intent store required")
	}
	db, err := sql.Open("mysql", "probe:"+pass+"@tcp("+addr+")/receiver")
	must(t, err)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

// Zero rows alone never authorize a receipt. Require the same target's
// unique intent and its signed post-mutation witness from ClickHouse.
func (r *eraseReceiver) receipt(ctx context.Context, claim string) (string, error) {
	if r.pauseReceipt {
		return "", ErrPending
	}
	var proof []byte
	err := r.journal.QueryRowContext(ctx, "SELECT receipt FROM intents WHERE target=? AND claim=?", r.target, claim).Scan(&proof)
	if err != nil {
		return "", err
	}
	if proof != nil {
		return hex.EncodeToString(proof), nil
	}
	sig, err := r.query(ctx, "SELECT proof FROM erase_journal WHERE status='applied' AND claim='"+claim+"'")
	if err != nil {
		return "", err
	}
	witness, err := hex.DecodeString(sig)
	if err != nil || !ed25519.Verify(r.signing.Public().(ed25519.PublicKey), mutationWitness(r.target, claim), witness) {
		return "", ErrPending
	}
	if !r.empty(ctx) {
		return "", ErrPending
	}
	proof = ed25519.Sign(r.signing, deletionProof(r.target, claim))
	_, err = r.journal.ExecContext(ctx, "UPDATE intents SET receipt=? WHERE target=? AND claim=? AND receipt IS NULL", proof, r.target, claim)
	if err != nil {
		return "", err
	}
	var stored []byte
	if err = r.journal.QueryRowContext(ctx, "SELECT receipt FROM intents WHERE target=? AND claim=?", r.target, claim).Scan(&stored); err != nil || !bytes.Equal(stored, proof) {
		return "", ErrPending
	}
	return hex.EncodeToString(stored), nil
}
