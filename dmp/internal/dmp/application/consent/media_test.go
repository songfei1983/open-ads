//go:build consentlive

package consent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/songfei1983/open-ads/identity"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

const fixtureDigest = "17cac85851be7b748ea019a3a82a8846e89e0c641c9aba9da30ef6935d28ff3e"

func TestMediaLookup(t *testing.T) {
	ctx := t.Context()
	s, _, key := fixture(t)
	s.RequestBinding = "rtb-signed-1/1"
	s.NormalizedDigest = fixtureDigest
	s.Tenant = "media-one"
	a := replica(t, s, key)
	must(t, a.Recover(ctx))
	must(t, a.Provision(ctx, s, time.Now().Add(time.Minute)))
	d := s
	d.Purpose, d.Recipient = "audience_disclosure", "dsp-a"
	d.ConsentRevision++
	must(t, a.ProvisionDisclosure(ctx, s, d, time.Now().Add(35*time.Second)))
	out := inbox(t, a, s, false)
	out.next = inbox(t, a, d, false)
	checkDSPBoundary(t, out.next, d)
	if out.next.Reconcile(ctx, d) == nil {
		t.Fatal("receipt before match")
	}
	b := replica(t, s, key)
	var delivered, attempted atomic.Int32
	handler := out.MediaGate()
	runMedia(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempted.Add(1)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, r)
		if rr.Code == 204 {
			delivered.Add(1)
			// Check while both receipts exist and before withdrawal can mask a scope bug.
			if err := checkReceiptPurposes(r.Context(), out); err != nil {
				t.Error(err)
			}
			mustDeny := b.BeginDeny(r.Context(), s.SubjectRef)
			if mustDeny != nil {
				t.Error(mustDeny)
			}
		}
		w.WriteHeader(rr.Code)
	}))
	if attempted.Load() != 2 || delivered.Load() != 1 {
		t.Fatalf("attempted %d delivered %d", attempted.Load(), delivered.Load())
	}
	var n int
	must(t, a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_handoff WHERE tenant=? AND state IN ('matched','delivered')", s.Tenant).Scan(&n))
	if n != 2 {
		t.Fatalf("handoffs %d", n)
	}
	must(t, out.next.Reconcile(ctx, d))
	drained(t, b, s, true)
	requireDenied(t, a, s)
}

func runMedia(t *testing.T, handler http.Handler) {
	t.Helper()
	server, client := leaf(t, x509.ExtKeyUsageServerAuth), leaf(t, x509.ExtKeyUsageClientAuth)
	roots := x509.NewCertPool()
	roots.AddCert(client.Leaf)
	srv := httptest.NewUnstartedServer(handler)
	srv.Config.ErrorLog = log.New(transportErrors{}, "", 0)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, Certificates: []tls.Certificate{server}}
	srv.StartTLS()
	defer srv.Close()
	data, err := json.Marshal(map[string]any{"URL": srv.URL, "Root": server.Leaf.Raw, "Client": client.Leaf.Raw, "Seed": client.PrivateKey.(ed25519.PrivateKey).Seed()})
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("MEDIA_BIN"), "-test.run=^TestSignedMediaFlow$", "-test.v", "-test.coverprofile="+filepath.Join(filepath.Dir(os.Getenv("MEDIA_BIN")), "media-"+t.Name()+".out"))
	cmd.Env = []string{"MEDIA_CHILD=yes"}
	cmd.Stdin = bytes.NewReader(data)
	result, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(result, []byte("--- PASS: TestSignedMediaFlow (")) {
		t.Fatalf("media process: %v %s", err, result)
	}
}

func TestPurposeSplit(t *testing.T) {
	ctx := t.Context()
	a, in, u := liveUse(t, "dual")
	s := in.Scope
	d := s
	d.Purpose, d.Recipient = "audience_disclosure", "dsp-a"
	d.ConsentRevision++
	if out, err := a.bindLookup(s, 443, nil, tls.Certificate{}); out != nil || !errors.Is(err, ErrDenied) {
		t.Fatal("accepted missing receiver certificate")
	}
	requireDenied(t, a, d)
	wrong := d
	wrong.RequestBinding = "other"
	if a.ProvisionDisclosure(ctx, s, wrong, time.Now().Add(time.Minute)) == nil {
		t.Fatal("cross request")
	}
	end := time.Now().Add(25 * time.Second)
	must(t, a.ProvisionDisclosure(ctx, s, d, end))
	replacement := d
	replacement.PolicyVersion++
	if err := a.ProvisionDisclosure(ctx, s, replacement, end); !errors.Is(err, ErrDenied) {
		t.Fatal("replaced existing disclosure")
	}
	requireDenied(t, a, replacement)

	requireDenied(t, a, d)
	out := inbox(t, a, s, false)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/internal/v1/media-lookup", nil)
	rec := httptest.NewRecorder()
	out.MediaGate().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || rec.Body.Len() != 0 {
		t.Fatal("media lookup without mTLS")
	}
	must(t, a.Finalize(ctx, u))
	must(t, out.Send(ctx, u))
	signed, sig, err := a.Issue(ctx, d)
	must(t, err)
	if signed.ExpiresAt.After(end) {
		t.Fatal("wrong expiry")
	}
	grant, err := a.Admit(ctx, d, signed, sig)
	must(t, err)
	must(t, a.Finalize(ctx, grant))
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	requireDenied(t, a, d)
	if a.transition(ctx, grant, true) == nil {
		t.Fatal("revoked dispatch")
	}
	drained(t, a, s, false)
	must(t, a.Cancel(ctx, d))
	drained(t, a, s, true)
}

func checkDSPBoundary(t *testing.T, out *Outbound, s identity.ConsentScope) {
	t.Helper()
	id := hex.EncodeToString(ticket(s))
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", id + "?other=1", 403}, {"DELETE", id, 405}, {"POST", id, 403},
	} {
		req, err := http.NewRequestWithContext(t.Context(), tc.method, out.base+tc.path, bytes.NewBufferString("{}"))
		must(t, err)
		resp, err := out.client.Do(req)
		must(t, err)
		if resp.Body.Close() != nil || resp.StatusCode != tc.code || resp.Header.Get("X-Receipt-ID") != "" {
			t.Fatal("unexpected DSP receipt")
		}
	}
}

func TestMediaNoDisclosure(t *testing.T) {
	ctx := t.Context()
	s, _, key := fixture(t)
	s.Tenant, s.RequestBinding, s.NormalizedDigest = "media-denied", "rtb-signed-1/1", fixtureDigest
	a := replica(t, s, key)
	must(t, a.Recover(ctx))
	must(t, a.Provision(ctx, s, time.Now().Add(time.Minute)))
	d := s
	d.Purpose, d.Recipient = "audience_disclosure", "dsp-a"
	out := inbox(t, a, s, false)
	out.next = inbox(t, a, d, false)
	runMedia(t, out.MediaGate())
	var n int
	must(t, a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_handoff WHERE tenant=? AND state='matched'", s.Tenant).Scan(&n))
	if n != 1 || out.next.Reconcile(ctx, d) == nil {
		t.Fatal("missing match or unauthorized disclosure")
	}
	requireDenied(t, a, d)
	if a.ProvisionDisclosure(ctx, s, d, time.Now().Add(time.Minute)) == nil {
		t.Fatal("retroactive permission")
	}
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	drained(t, a, s, true)
}

func TestDSPUncertain(t *testing.T) {
	ctx := t.Context()
	s, _, key := fixture(t)
	s.Tenant, s.RequestBinding, s.NormalizedDigest = "media-unknown", "rtb-signed-1/1", fixtureDigest
	a := replica(t, s, key)
	must(t, a.Recover(ctx))
	must(t, a.Provision(ctx, s, time.Now().Add(time.Minute)))
	d := s
	d.Purpose, d.Recipient = "audience_disclosure", "dsp-a"
	must(t, a.ProvisionDisclosure(ctx, s, d, time.Now().Add(30*time.Second)))
	out := inbox(t, a, s, false)
	out.next = inbox(t, a, d, true)
	runMedia(t, out.MediaGate())
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	if a.Cancel(ctx, d) == nil {
		t.Fatal("cancelled ambiguous disclosure")
	}
	drained(t, a, s, false)
}

func TestDSPRecovery(t *testing.T) {
	ctx := t.Context()
	d, _, key := fixture(t)
	d.Tenant, d.RequestBinding, d.NormalizedDigest = "media-unknown", "rtb-signed-1/1", fixtureDigest
	d.Purpose, d.Recipient = "audience_disclosure", "dsp-a"
	a := replica(t, d, key)
	must(t, a.Recover(ctx))
	requireDenied(t, a, d)
	drained(t, a, d, false)
	out := inbox(t, a, d, false)
	must(t, out.Reconcile(ctx, d))
	must(t, out.Reconcile(ctx, d))
	drained(t, a, d, true)
	requireDenied(t, a, d)
}
