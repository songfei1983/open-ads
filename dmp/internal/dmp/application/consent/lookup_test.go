//go:build consentlive

package consent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/gate"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/valkey"
	"github.com/songfei1983/open-ads/identity"
	"github.com/songfei1983/open-ads/identity/consenttest"
)

// The SSP binary inherits neither the authority environment nor its signing seed.
func inbox(t *testing.T, a *Synthetic, s identity.ConsentScope, drop bool) *Outbound {
	t.Helper()
	role := "SSP"
	audienceKey := ""
	if s.Purpose == "audience_disclosure" {
		role = "DSP"
		audienceKey = rand.Text() + rand.Text()
	}
	port, server, client := startPeer(t, s, drop, role, role, audienceKey)
	if role == "DSP" {
		o := a.bind(s.Recipient, port, server.Leaf, client)
		o.lookup = &s
		o.base += "internal/v1/synthetic-disclosure/"
		o.audienceKey = audienceKey
		return o
	}
	o, err := a.bindLookup(s, port, server.Leaf, client)
	must(t, err)
	return o
}

func TestLookupExit(t *testing.T) {
	ctx := t.Context()
	a, in, u := liveUse(t, "ssp-lookup")
	out := inbox(t, a, in.Scope, true)
	b := replica(t, in.Scope, ed25519.NewKeyFromSeed(in.Seed))
	for _, purpose := range []string{"audience_disclosure", "measurement", "frequency", "attribution", "training", "export"} {
		bad := in.Scope
		bad.Purpose = purpose
		if _, err := a.bindLookup(bad, 443, leaf(t, x509.ExtKeyUsageServerAuth).Leaf, leaf(t, x509.ExtKeyUsageClientAuth)); err == nil {
			t.Fatal("unexpected purpose")
		}
	}
	wrong := u
	wrong.expected.Recipient = "ssp-b"
	if out.Send(ctx, wrong) == nil || out.Reconcile(ctx, wrong.expected) == nil {
		t.Fatal("recipient")
	}
	if out.Send(ctx, u) == nil {
		t.Fatal("unregistered dispatch")
	}
	child := peer(t, in)(false)
	must(t, child.Wait())
	if !errors.Is(out.Send(ctx, u), ErrPending) {
		t.Fatal("expected lost reply")
	}
	if out.Send(ctx, u) == nil || b.Cancel(ctx, in.Scope) == nil {
		t.Fatal("reopened or cancelled")
	}
	must(t, b.BeginDeny(ctx, in.Scope.SubjectRef))
	drained(t, a, in.Scope, false)
	requireDenied(t, a, in.Scope)
}

func TestLookupRecovery(t *testing.T) {
	ctx := t.Context()
	s, _, key := fixture(t)
	s.Tenant = "ssp-lookup"
	a := replica(t, s, key)
	must(t, a.Recover(ctx))
	drained(t, a, s, false)
	out := inbox(t, a, s, false)
	must(t, out.Reconcile(ctx, s))
	must(t, out.Reconcile(ctx, s))
	drained(t, a, s, true)
	requireDenied(t, a, s)
}

func TestLookupFence(t *testing.T) {
	ctx := t.Context()
	a, in, u := liveUse(t, "ssp-fence")
	out := inbox(t, a, in.Scope, false)
	resume := peer(t, in)
	must(t, a.BeginDeny(ctx, in.Scope.SubjectRef))
	must(t, resume(true).Wait())
	if out.Send(ctx, u) == nil || out.Reconcile(ctx, in.Scope) == nil {
		t.Fatal("late delivery")
	}
	drained(t, a, in.Scope, true)
}

func TestLookupSend(t *testing.T) {
	ctx := t.Context()
	a, in, u := liveUse(t, "ssp-direct")
	out := inbox(t, a, in.Scope, false)
	rejectOtherInputs(t, out, in.Scope)
	tr := out.client.Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.Certificates = []tls.Certificate{}
	c := &http.Client{Transport: tr, Timeout: time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, out.base+hex.EncodeToString(ticket(in.Scope)), nil)
	must(t, err)
	if res, e := c.Do(req); e == nil {
		must(t, res.Body.Close())
		t.Fatal("unauthenticated transport accepted")
	}
	must(t, a.Finalize(ctx, u))
	bad := u
	bad.signature = append([]byte(nil), u.signature...)
	bad.signature[0] ^= 1
	if out.Send(ctx, bad) == nil {
		t.Fatal("bad signature")
	}
	a.authority.now = func() time.Time { return in.Claims.ExpiresAt }
	if out.Send(ctx, u) == nil {
		t.Fatal("expired")
	}
	a.authority.now = time.Now
	saved := a.gate
	a.gate = gate.New(&valkey.Client{Address: "127.0.0.1:0", Timeout: time.Second}, in.Scope.Tenant)
	if out.Send(ctx, u) == nil {
		t.Fatal("unavailable gate")
	}
	a.gate = saved
	must(t, out.Send(ctx, u))
	if out.Send(ctx, u) == nil {
		t.Fatal("replay")
	}
	must(t, a.BeginDeny(ctx, in.Scope.SubjectRef))
	drained(t, a, in.Scope, true)
}

func rejectOtherInputs(t *testing.T, out *Outbound, s identity.ConsentScope) {
	t.Helper()
	id := hex.EncodeToString(ticket(s))
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", id + "?other=1", 403}, {"DELETE", id, 405}, {"POST", id, 400}, {"GET", id, 404},
	} {
		req, err := http.NewRequestWithContext(t.Context(), tc.method, out.base+tc.path, strings.NewReader("{}"))
		must(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := out.client.Do(req)
		must(t, err)
		if resp.Body.Close() != nil || resp.StatusCode != tc.code || resp.Header.Get("X-Receipt-ID") != "" {
			t.Fatal("unexpected receipt")
		}
	}
}

func startPeer(t *testing.T, s identity.ConsentScope, drop bool, role, testName, audienceKey string) (int, tls.Certificate, tls.Certificate) {
	t.Helper()
	return pinnedPeer(t, s, drop, role, testName, audienceKey, [32]byte{}, [32]byte{}, 0)
}
func pinnedPeer(t *testing.T, s identity.ConsentScope, drop bool, role, testName, audienceKey string, digest, hold [32]byte, until int64, pins ...consenttest.FrequencyPin) (int, tls.Certificate, tls.Certificate) {
	t.Helper()
	server, client := leaf(t, x509.ExtKeyUsageServerAuth), leaf(t, x509.ExtKeyUsageClientAuth)
	// t.Context is cancelled before cleanup. Allow the child to flush its race
	// and coverage results after closing stdin, still with a hard time bound.
	ctx2 := context.WithoutCancel(t.Context())
	ctx, cancel := context.WithTimeout(ctx2, 30*time.Second)
	t.Cleanup(cancel)
	bin := os.Getenv(role + "_INBOX_BIN")
	profile := strings.ToLower(role) + "-" + t.Name()
	if testName == "DSPFrequency" {
		profile += "-" + rand.Text()
	}
	cmd := exec.CommandContext(ctx, bin, "-test.run=^Test"+testName+"Inbox$", "-test.coverprofile="+filepath.Join(filepath.Dir(bin), profile+".out"))
	cmd.Env = []string{"INBOX_SQL=" + os.Getenv(role+"_SQL"), "INBOX_PASSWORD=" + os.Getenv(role+"_PASSWORD")}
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
	must(t, json.NewEncoder(in).Encode(map[string]any{
		"Client": client.Leaf.Raw, "Server": server.Leaf.Raw, "Key": server.PrivateKey.(ed25519.PrivateKey).Seed(),
		"FrequencyPins": pins, "FrequencyDigest": digest, "FrequencyHold": hold, "FrequencyUntil": until, "Ticket": hex.EncodeToString(ticket(s)), "Drop": drop, "AudienceKey": audienceKey, "Tenant": s.Tenant,
	}))
	var port int
	must(t, json.NewDecoder(out).Decode(&port))
	return port, server, client
}
