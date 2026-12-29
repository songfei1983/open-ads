//go:build consentlive

package consent

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func leaf(t *testing.T, usage x509.ExtKeyUsage) tls.Certificate {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	must(t, err)
	c, err := x509.ParseCertificate(der)
	must(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: c}
}

func receiver(t *testing.T, a *Synthetic, recipient string, drop bool) (*Outbound, *atomic.Int32) {
	t.Helper()
	count := new(atomic.Int32)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Path[1:]
		if r.Method == http.MethodPost {
			count.Add(1)
			if _, err := a.db.ExecContext(r.Context(), "INSERT INTO synthetic_receipt VALUES (?)", id); err != nil {
				t.Error(err)
				w.WriteHeader(500)
				return
			}
			if drop {
				panic(http.ErrAbortHandler)
			}
		}
		var ack string
		if a.db.QueryRowContext(r.Context(), "SELECT id FROM synthetic_receipt WHERE id=?", id).Scan(&ack) != nil {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("X-Receipt-ID", ack)
		w.WriteHeader(204)
	}))
	client := leaf(t, x509.ExtKeyUsageClientAuth)
	roots := x509.NewCertPool()
	roots.AddCert(client.Leaf)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, Certificates: []tls.Certificate{leaf(t, x509.ExtKeyUsageServerAuth)}}
	srv.Config.ErrorLog = log.New(transportErrors{}, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return a.bind(recipient, srv.Listener.Addr().(*net.TCPAddr).Port, srv.Certificate(), client), count
}

func TestDelivery(t *testing.T) {
	ctx := t.Context()
	a, in, u := liveUse(t, "delivered")
	out, count := receiver(t, a, in.Scope.Recipient, false)
	if out.Send(ctx, u) == nil {
		t.Fatal("unregistered send")
	}
	must(t, a.Finalize(ctx, u))
	wrong := in.Scope
	wrong.Tenant = "lost"
	if a.Cancel(ctx, wrong) == nil || out.Reconcile(ctx, wrong) == nil {
		t.Fatal("foreign tenant")
	}
	if out.Reconcile(ctx, in.Scope) == nil {
		t.Fatal("no receipt")
	}
	ch := make(chan error, 2)
	for range 2 {
		go func() { ch <- out.Send(ctx, u) }()
	}
	x, y := <-ch, <-ch
	if (x == nil) == (y == nil) || count.Load() != 1 {
		t.Fatalf("send %v %v posts=%d", x, y, count.Load())
	}
	must(t, a.Finalize(ctx, u))
	if out.Send(ctx, u) == nil {
		t.Fatal("reopened")
	}
	must(t, a.BeginDeny(ctx, in.Scope.SubjectRef))
	drained(t, a, in.Scope, true)
}

func TestLostReceipt(t *testing.T) {
	ctx := t.Context()
	a, in, u := liveUse(t, "lost")
	out, count := receiver(t, a, in.Scope.Recipient, true)
	must(t, a.Finalize(ctx, u))
	if !errors.Is(out.Send(ctx, u), ErrPending) || count.Load() != 1 {
		t.Fatal("lost reply")
	}
	if a.Cancel(ctx, in.Scope) == nil || out.Send(ctx, u) == nil {
		t.Fatal("ambiguous dispatch")
	}
	must(t, a.BeginDeny(ctx, in.Scope.SubjectRef))
	drained(t, a, in.Scope, false)
	b, v, z := liveUse(t, "timeout")
	must(t, b.Finalize(ctx, z))
	time.Sleep(2100 * time.Millisecond)
	must(t, b.Finalize(ctx, z))
	other, _ := receiver(t, b, v.Scope.Recipient, false)
	if other.Send(ctx, z) == nil {
		t.Fatal("renewed lease")
	}
	must(t, b.BeginDeny(ctx, v.Scope.SubjectRef))
	drained(t, b, v.Scope, false)
	must(t, b.Cancel(ctx, v.Scope))
	drained(t, b, v.Scope, true)
	drained(t, a, in.Scope, false)
}

func TestReceiptRestart(t *testing.T) {
	ctx := t.Context()
	s, _, key := fixture(t)
	s.Tenant = "lost"
	a := replica(t, s, key)
	must(t, a.Recover(ctx))
	drained(t, a, s, false)
	out, count := receiver(t, a, s.Recipient, false)
	if a.Cancel(ctx, s) == nil {
		t.Fatal("cancelled unknown")
	}
	if count.Load() != 0 {
		t.Fatal("unexpected post")
	}
	must(t, out.Reconcile(ctx, s))
	must(t, out.Reconcile(ctx, s))
	drained(t, a, s, true)
	if count.Load() != 0 {
		t.Fatal("replayed post")
	}
	var n int
	must(t, a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_receipt WHERE id=?", hex.EncodeToString(ticket(s))).Scan(&n))
	if n != 1 {
		t.Fatal("missing receipt")
	}
}

func TestHandoffFaults(t *testing.T) {
	ctx := t.Context()
	a, in, u := liveUse(t, "fault")
	_, err := a.db.ExecContext(ctx, "CREATE TRIGGER fail_registration BEFORE INSERT ON synthetic_handoff FOR EACH ROW SIGNAL SQLSTATE '45000'")
	must(t, err)
	if a.Finalize(ctx, u) == nil {
		t.Fatal("registration failure")
	}
	_, err = a.db.ExecContext(ctx, "DROP TRIGGER fail_registration")
	must(t, err)
	out, count := receiver(t, a, in.Scope.Recipient, false)
	if out.Send(ctx, u) == nil {
		t.Fatal("dispatch after failed registration")
	}
	must(t, a.Finalize(ctx, u))
	foreign, _ := receiver(t, a, "foreign", false)
	if foreign.Send(ctx, u) == nil {
		t.Fatal("recipient mismatch")
	}
	tr := out.client.Transport.(*http.Transport)
	tr.TLSClientConfig.Certificates = []tls.Certificate{leaf(t, x509.ExtKeyUsageClientAuth)}
	if !errors.Is(out.Send(ctx, u), ErrPending) || count.Load() != 0 {
		t.Fatal("untrusted client")
	}
	must(t, a.BeginDeny(ctx, in.Scope.SubjectRef))
	trusted, _ := receiver(t, a, in.Scope.Recipient, false)
	if trusted.Reconcile(ctx, in.Scope) == nil || a.Cancel(ctx, in.Scope) == nil {
		t.Fatal("unknown dispatch resolved")
	}
	drained(t, a, in.Scope, false)
}

// net/http includes the peer address in handshake errors. Emit only a category.
type transportErrors struct{}

func (transportErrors) Write(p []byte) (int, error) {
	_, err := os.Stderr.WriteString("synthetic_transport_error\n")
	return len(p), err
}
