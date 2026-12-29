//go:build consentlive

package consent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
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
	out := inbox(t, a, s, false)
	b := replica(t, s, key)
	var delivered, attempted atomic.Int32
	handler := out.MediaGate()
	runMedia(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempted.Add(1)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, r)
		if rr.Code == 204 {
			delivered.Add(1)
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
	cmd := exec.CommandContext(ctx, os.Getenv("MEDIA_BIN"), "-test.run=^TestSignedMediaFlow$", "-test.v", "-test.coverprofile="+filepath.Join(filepath.Dir(os.Getenv("MEDIA_BIN")), "media-flow.out"))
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
	requireDenied(t, a, d)
	wrong := d
	wrong.RequestBinding = "other"
	if a.ProvisionDisclosure(ctx, s, wrong, time.Now().Add(time.Minute)) == nil {
		t.Fatal("cross request")
	}
	end := time.Now().Add(25 * time.Second)
	must(t, a.ProvisionDisclosure(ctx, s, d, end))
	requireDenied(t, a, d)
	out := inbox(t, a, s, false)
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
