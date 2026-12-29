//go:build consentlive

package consent

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

type signedUse struct {
	Scope     identity.ConsentScope
	Claims    identity.ConsentDecision
	Signature []byte
	Seed      []byte
}

func liveUse(t *testing.T, tenant string) (*Synthetic, signedUse, Admission) {
	t.Helper()
	ctx := t.Context()
	s, _, key := fixture(t)
	s.Tenant = tenant
	a := replica(t, s, key)
	must(t, a.Recover(ctx))
	must(t, a.Provision(ctx, s, time.Now().Add(time.Minute)))
	d, sig, err := a.Issue(ctx, s)
	must(t, err)
	u, err := a.Admit(ctx, s, d, sig)
	must(t, err)
	return a, signedUse{s, d, sig, key.Seed()}, u
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Child uses independent SQL and Valkey pools and gets test credentials only
// through stdin. The parent and child issue concurrent finalize attempts.
func runPeer(t *testing.T) {
	if os.Getenv("CONSENT_CHILD") != "yes" {
		t.Fatal("child process only")
	}
	var in signedUse
	dec := json.NewDecoder(os.Stdin)
	must(t, dec.Decode(&in))
	b := replica(t, in.Scope, ed25519.NewKeyFromSeed(in.Seed))
	u, err := b.Admit(t.Context(), in.Scope, in.Claims, in.Signature)
	must(t, err)
	fmt.Println("admitted")
	var deny bool
	must(t, dec.Decode(&deny))
	err = b.Finalize(t.Context(), u)
	if (deny && !errors.Is(err, ErrDenied)) || (!deny && err != nil) {
		t.Fatalf("peer denial=%v err=%v", deny, err)
	}
}

func peer(t *testing.T, in signedUse) func(bool) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestHandoffOrder$")
	cmd.Env = append(os.Environ(), "CONSENT_CHILD=yes")
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	must(t, err)
	pipe, err := cmd.StdinPipe()
	must(t, err)
	must(t, cmd.Start())
	encoder := json.NewEncoder(pipe)
	must(t, encoder.Encode(in))
	line, err := bufio.NewReader(out).ReadString('\n')
	must(t, err)
	if line != "admitted\n" {
		t.Fatal("peer did not admit")
	}
	return func(deny bool) *exec.Cmd {
		must(t, encoder.Encode(deny))
		must(t, pipe.Close())
		return cmd
	}
}

func TestHandoffOrder(t *testing.T) {
	if os.Getenv("CONSENT_CHILD") == "yes" {
		runPeer(t)
		return
	}
	ctx := t.Context()
	a, in, u := liveUse(t, "deny-first")
	b := replica(t, in.Scope, ed25519.NewKeyFromSeed(in.Seed))
	if ok, err := a.Drained(ctx, in.Scope.SubjectRef); err == nil && ok {
		t.Fatal("drained without fence")
	}
	resume := peer(t, in)
	must(t, b.BeginDeny(ctx, in.Scope.SubjectRef))
	must(t, resume(true).Wait())
	if a.Finalize(ctx, u) == nil {
		t.Fatal("late finalize")
	}
	drained(t, b, in.Scope, true)
	a, in, u = liveUse(t, "final-first")
	child := peer(t, in)(false)
	must(t, a.Finalize(ctx, u))
	must(t, child.Wait())
	must(t, a.Finalize(ctx, u))
	b = replica(t, in.Scope, ed25519.NewKeyFromSeed(in.Seed))
	must(t, b.BeginDeny(ctx, in.Scope.SubjectRef))
	drained(t, b, in.Scope, false)
	out, count := receiver(t, a, in.Scope.Recipient, false)
	if out.Send(ctx, u) == nil || count.Load() != 0 {
		t.Fatal("sent after deny")
	}
	must(t, a.Cancel(ctx, in.Scope))
	must(t, b.Cancel(ctx, in.Scope))
	drained(t, b, in.Scope, true)
}

func drained(t *testing.T, a *Synthetic, s identity.ConsentScope, want bool) {
	t.Helper()
	ok, err := a.Drained(t.Context(), s.SubjectRef)
	if err != nil || ok != want {
		t.Fatalf("drained=%v want=%v error=%v", ok, want, err)
	}
}

func TestHandoffInvalid(t *testing.T) {
	ctx := t.Context()
	a, in, u := liveUse(t, "invalid")
	wrong := in.Scope
	wrong.Recipient = "other"
	if _, err := a.Admit(ctx, wrong, in.Claims, in.Signature); err == nil {
		t.Fatal("recipient")
	}
	bad := append([]byte(nil), in.Signature...)
	bad[0] ^= 1
	if _, err := a.Admit(ctx, in.Scope, in.Claims, bad); err == nil {
		t.Fatal("bad signature")
	}
	if a.Finalize(ctx, Admission{}) == nil {
		t.Fatal("zero admission")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if a.Finalize(cancelled, u) == nil {
		t.Fatal("cancelled context")
	}
	a.authority.now = func() time.Time { return in.Claims.ExpiresAt }
	if !errors.Is(a.Finalize(ctx, u), ErrDenied) {
		t.Fatal("expired")
	}
	a.authority.now = time.Now
	_, err := a.db.ExecContext(ctx, "UPDATE synthetic_consent SET deny_epoch=deny_epoch+1 WHERE tenant=?", in.Scope.Tenant)
	must(t, err)
	if a.Finalize(ctx, u) == nil {
		t.Fatal("epoch changed")
	}
}
