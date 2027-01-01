//go:build consentlive && frequencylive

package consent

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func frequencyPort(t *testing.T, n byte, drop bool) (*Outbound, Admission) {
	t.Helper()
	a, b, f := frequencyFixture(t)
	f.Subject[0] = n
	f.Hold = sha256.Sum256([]byte{n, 77})
	s, err := a.FrequencyScope(f)
	must(t, err)
	if strings.Contains(f.body(s), hex.EncodeToString(f.Hold[:])) {
		t.Fatal("raw hold disclosed")
	}
	port, server, client := pinnedPeer(t, s, drop, "DSP", "DSPFrequency", "", sha256.Sum256([]byte(f.body(s))), f.Hold, f.Until.UnixMicro())
	dst, err := b.bindFrequency(f, port, server.Leaf, client)
	must(t, err)
	ctx := t.Context()
	must(t, a.GrantFrequency(ctx, f))
	d, sig, err := a.Issue(ctx, s)
	must(t, err)
	u, err := b.Admit(ctx, s, d, sig)
	must(t, err)
	if dst.Send(ctx, u) == nil || dst.Reconcile(ctx, s) == nil {
		t.Fatal("before finalize")
	}
	must(t, a.Finalize(ctx, u))
	generic, count := receiver(t, a, s.Recipient, false)
	if generic.Send(ctx, u) == nil || count.Load() != 0 {
		t.Fatal("generic route")
	}
	return dst, u
}
func TestFrequencyDelivery(t *testing.T) {
	o, u := frequencyPort(t, 31, false)
	ctx := t.Context()
	s := u.expected
	if o.frequencyBody == "" || strings.Contains(o.frequencyBody, s.SubjectRef) {
		t.Fatal("payload")
	}
	bad := s
	bad.Purpose = "measurement"
	if o.matches(bad) {
		t.Fatal("wrong purpose")
	}
	probeFrequency(t, o, u, strings.Replace(o.frequencyBody, "frequency", "measurement", 1), 403)
	probeFrequency(t, o, u, strings.Replace(o.frequencyBody, frequencyHash("seat", s.Tenant+"/"+s.Recipient+"/"+s.SubjectRef), s.SubjectRef, 1), 403)
	if o.closeFrequency(ctx, bad) == nil {
		t.Fatal("wrong close scope")
	}
	must(t, o.Send(ctx, u))
	if o.Send(ctx, u) == nil {
		t.Fatal("duplicate")
	}
	probeFrequency(t, o, u, o.frequencyBody, 409)
	must(t, o.a.BeginDeny(ctx, s.SubjectRef))
	must(t, o.closeFrequency(ctx, s))
	must(t, o.Reconcile(ctx, s))
}
func TestFrequencyLost(t *testing.T) {
	o, u := frequencyPort(t, 32, true)
	ctx := t.Context()
	s := u.expected
	if !errors.Is(o.Send(ctx, u), ErrPending) {
		t.Fatal("lost acknowledgement")
	}
	must(t, o.a.BeginDeny(ctx, s.SubjectRef))
	if done, e := o.a.Drained(ctx, s.SubjectRef); done || e != nil {
		t.Fatal("unknown drained")
	}
	must(t, o.closeFrequency(ctx, s))
	if !errors.Is(o.completeFrequency(ctx, s), ErrPending) {
		t.Fatal("closed with pending delivery")
	}
	if o.Send(ctx, u) == nil {
		t.Fatal("resent")
	}
	must(t, o.Reconcile(ctx, s))
	must(t, o.Reconcile(ctx, s))
	if done, e := o.a.Drained(ctx, s.SubjectRef); !done || e != nil {
		t.Fatal("missing receipt", e)
	}
	must(t, o.completeFrequency(ctx, s))
}
func TestFrequencyClosed(t *testing.T) {
	o, u := frequencyPort(t, 33, false)
	ctx := t.Context()
	s := u.expected
	if o.closeFrequency(ctx, s) == nil {
		t.Fatal("not revoked")
	}
	must(t, o.a.transition(ctx, u, true))
	must(t, o.a.BeginDeny(ctx, s.SubjectRef))
	must(t, o.closeFrequency(ctx, s))
	must(t, o.closeFrequency(ctx, s))
	probeFrequency(t, o, u, o.frequencyBody, 409)
	if !errors.Is(o.Reconcile(ctx, s), ErrPending) {
		t.Fatal("false receipt")
	}
	if done, e := o.a.Drained(ctx, s.SubjectRef); done || e != nil {
		t.Fatal("unknown drained")
	}
}
func probeFrequency(t *testing.T, o *Outbound, u Admission, body string, want int) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", o.base+hex.EncodeToString(ticket(u.expected)), strings.NewReader(body))
	must(t, err)
	req.Header.Set("Content-Type", "application/json")
	res, err := o.client.Do(req)
	must(t, err)
	must(t, res.Body.Close())
	if res.StatusCode != want {
		t.Fatal(res.StatusCode)
	}
}
