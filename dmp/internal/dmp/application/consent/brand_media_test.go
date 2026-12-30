//go:build consentlive && qualitylive

package consent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

// The control pipe selects only the actual auction. All policy and release
// values are pinned independently of the SSP and of the public request.
func TestBrandMedia(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	bin := os.Getenv("MEDIA_BIN")
	cmd := exec.CommandContext(ctx, bin, "-test.run=^TestSignedBrandMedia$", "-test.coverprofile="+filepath.Join(filepath.Dir(bin), "media-"+t.Name()+".out"))
	cmd.Env = []string{"MEDIA_CHILD=yes"}
	stdin, err := cmd.StdinPipe()
	must(t, err)
	stdout, err := cmd.StdoutPipe()
	must(t, err)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	must(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			if err := cmd.Wait(); err != nil {
				t.Log("child stopped", err)
			}
		}
	}()
	out := json.NewEncoder(stdin)
	in := bufio.NewReader(io.LimitReader(stdout, 4096))
	read := func(v any) {
		line, err := in.ReadBytes('\n')
		if err != nil || json.Unmarshal(line, v) != nil {
			t.Fatal("child control failed")
		}
	}
	until := time.Now().UTC().Add(30 * time.Second).Truncate(time.Microsecond)
	must(t, out.Encode(until))
	item := Brand{Imp: [16]byte{15: 1}, Advertiser: [16]byte{3}, Content: 1, Classification: 2, Supply: 1, Policy: 3, Outcome: "review", Until: until, Revision: 4, Epoch: 5}
	read(&item.Auction)
	base, _, key := fixture(t)
	base.Tenant = "018f7a3b2c9d7e1fa3b4c5d6e7f89001"
	_, err = hex.Decode(item.Property[:], []byte("018f7a3b2c9d7e1fa3b4c5d6e7f89003"))
	must(t, err)
	a, b := replica(t, base, key), replica(t, base, key)
	must(t, a.Recover(ctx))
	scope, err := a.BrandScope(item)
	must(t, err)
	dst := brandPeer(t, b, item, scope, false)
	expected := identity.BrandFrame{Auction: item.Auction, Imp: item.Imp, Property: item.Property, Advertiser: item.Advertiser, Content: item.Content, Classification: item.Classification, Supply: item.Supply, Policy: item.Policy, Outcome: item.Outcome, Until: item.Until}
	_, err = hex.Decode(expected.Tenant[:], []byte(scope.Tenant))
	must(t, err)
	serveFrame(t, out, expected, a, b, scope, dst)
	exerciseGrant(t, ctx, read, out, a, b, item, scope, dst)
	rest, err := io.ReadAll(in)
	must(t, err)
	if err = cmd.Wait(); err != nil || !bytes.HasPrefix(rest, []byte("PASS\n")) {
		t.Fatalf("media child %v; stderr length %d", err, stderr.Len())
	}
}

func serveFrame(t *testing.T, out *json.Encoder, expected identity.BrandFrame, a, b *Synthetic, scope identity.ConsentScope, dst *Outbound) {
	until := expected.Until
	server, client := leaf(t, x509.ExtKeyUsageServerAuth), leaf(t, x509.ExtKeyUsageClientAuth)
	roots := x509.NewCertPool()
	roots.AddCert(client.Leaf)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, e := io.ReadAll(io.LimitReader(r.Body, 65))
		if e != nil || r.Method != "POST" || r.RequestURI != "/brand" || string(raw) != expected.Digest() || !time.Now().Before(until) {
			w.WriteHeader(403)
			return
		}
		d, sig, e := a.Issue(r.Context(), scope)
		if e != nil {
			w.WriteHeader(403)
			return
		}
		admission, e := b.Admit(r.Context(), scope, d, sig)
		if e != nil || b.Finalize(r.Context(), admission) != nil || dst.Send(r.Context(), admission) != nil {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(204)
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, Certificates: []tls.Certificate{server}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	must(t, out.Encode(map[string]any{"URL": srv.URL, "Root": server.Leaf.Raw, "Client": client.Leaf.Raw, "Seed": client.PrivateKey.(ed25519.PrivateKey).Seed()}))
}

func exerciseGrant(t *testing.T, ctx context.Context, read func(any), out *json.Encoder, a, b *Synthetic, item Brand, scope identity.ConsentScope, dst *Outbound) {
	var phase string
	read(&phase)
	if phase != "authorize" {
		t.Fatal("missing grant phase")
	}
	must(t, a.GrantBrand(ctx, item, item.Until))
	must(t, out.Encode(phase))
	read(&phase)
	if phase != "withdraw" {
		t.Fatal("missing withdrawal phase")
	}
	must(t, dst.Reconcile(ctx, scope))
	must(t, b.BeginDeny(ctx, scope.SubjectRef))
	if d, sig, e := a.Issue(ctx, scope); e == nil || sig != nil || d != (identity.ConsentDecision{}) {
		t.Fatal("withdrawn decision")
	}
	must(t, out.Encode(phase))
}
