//go:build qualitylive && consentlive

package consent

import (
	"crypto/x509"
	"errors"
	"github.com/songfei1983/open-ads/identity"
	"testing"
	"time"
)

func brandAdmission(t *testing.T, a *Synthetic, b Brand, s identity.ConsentScope) Admission {
	t.Helper()
	ctx := t.Context()
	must(t, a.GrantBrand(ctx, b, b.Until))
	d, sig, err := a.Issue(ctx, s)
	must(t, err)
	u, err := a.Admit(ctx, s, d, sig)
	must(t, err)
	return u
}

func TestBrandDelivery(t *testing.T) {
	ctx := t.Context()
	a, b, item, s := brandFixture(t, "delivery")
	dst := brandPeer(t, b, item, s, false)
	requireDenied(t, a, s)
	if dst.Send(ctx, Admission{}) == nil {
		t.Fatal("missing admission")
	}
	u := brandAdmission(t, a, item, s)
	if dst.Send(ctx, u) == nil {
		t.Fatal("no finalize")
	}
	must(t, b.Finalize(ctx, u))
	generic, count := receiver(t, a, s.Recipient, false)
	if generic.Send(ctx, u) == nil || generic.Reconcile(ctx, s) == nil || count.Load() != 0 {
		t.Fatal("generic route")
	}
	wrong := item
	wrong.Outcome = "block"
	mismatch := *dst
	alt, err := b.BrandScope(wrong)
	must(t, err)
	mismatch.lookup = &alt
	if mismatch.brandBody(alt) != "" {
		t.Fatal("payload mismatched binding")
	}
	if mismatch.Send(ctx, u) == nil {
		t.Fatal("wrong body")
	}
	wrongScope := s
	wrongScope.PolicyVersion++
	if dst.Reconcile(ctx, wrongScope) == nil {
		t.Fatal("foreign receipt")
	}
	must(t, dst.Send(ctx, u))
	if dst.Send(ctx, u) == nil {
		t.Fatal("duplicate")
	}
	must(t, dst.Reconcile(ctx, s))
}

func TestBrandRevoked(t *testing.T) {
	ctx := t.Context()
	a, b, item, s := brandFixture(t, "revoked")
	dst := brandPeer(t, b, item, s, false)
	u := brandAdmission(t, a, item, s)
	must(t, a.Finalize(ctx, u))
	must(t, b.BeginDeny(ctx, s.SubjectRef))
	if dst.Send(ctx, u) == nil {
		t.Fatal("withdrawn")
	}
	must(t, a.Cancel(ctx, s))
}

func TestBrandExpired(t *testing.T) {
	ctx := t.Context()
	a, b, item, s := brandFixture(t, "expired")
	dst := brandPeer(t, b, item, s, false)
	u := brandAdmission(t, a, item, s)
	must(t, a.Finalize(ctx, u))
	b.authority.now = func() time.Time { return item.Until }
	if dst.Send(ctx, u) == nil {
		t.Fatal("stale decision")
	}
	must(t, a.Cancel(ctx, s))
}

func TestBrandDrop(t *testing.T) {
	ctx := t.Context()
	a, b, item, s := brandFixture(t, "drop")
	dst := brandPeer(t, b, item, s, true)
	u := brandAdmission(t, a, item, s)
	must(t, a.Finalize(ctx, u))
	if !errors.Is(dst.Send(ctx, u), ErrPending) {
		t.Fatal("expected unknown")
	}
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	if done, err := b.Drained(ctx, s.SubjectRef); err != nil || done {
		t.Fatal("unknown delivery drained")
	}
	if dst.Send(ctx, u) == nil {
		t.Fatal("resend")
	}
	must(t, dst.Reconcile(ctx, s))
	if done, err := b.Drained(ctx, s.SubjectRef); err != nil || !done {
		t.Fatal("receipt not applied")
	}
}

func brandPeer(t *testing.T, a *Synthetic, b Brand, s identity.ConsentScope, drop bool) *Outbound {
	t.Helper()
	port, server, client := startPeer(t, s, drop, "DSP", "DSPBrand", "")
	dst, err := a.BindBrand(b, port, server.Leaf, client)
	must(t, err)
	return dst
}

func TestBrandUntrusted(t *testing.T) {
	ctx := t.Context()
	a, b, item, s := brandFixture(t, "untrusted")
	port, server, client := startPeer(t, s, false, "DSP", "DSPBrand", "")
	wrong, err := b.BindBrand(item, port, server.Leaf, leaf(t, x509.ExtKeyUsageClientAuth))
	must(t, err)
	trusted, err := b.BindBrand(item, port, server.Leaf, client)
	must(t, err)
	if !errors.Is(trusted.Reconcile(ctx, s), ErrDenied) {
		t.Fatal("unclaimed lookup")
	}
	u := brandAdmission(t, a, item, s)
	must(t, a.Finalize(ctx, u))
	if !errors.Is(wrong.Send(ctx, u), ErrPending) {
		t.Fatal("client cert")
	}
	if !errors.Is(trusted.Reconcile(ctx, s), ErrPending) {
		t.Fatal("missing receipt")
	}
	if trusted.Send(ctx, u) == nil {
		t.Fatal("blind retry")
	}
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	if done, err := a.Drained(ctx, s.SubjectRef); err != nil || done {
		t.Fatal("missing receipt drained")
	}
}
