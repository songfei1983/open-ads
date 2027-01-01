//go:build consentlive && frequencylive

package consent

import (
	"crypto/sha256"
	"errors"
	"testing"
)

type frequencyPair struct {
	peer [2]*Outbound
	u    [2]Admission
}

func newFrequencyPair(t *testing.T, id byte) frequencyPair {
	t.Helper()
	ctx := t.Context()
	a, b, f := frequencyFixture(t)
	f.Subject[0] = id
	var p frequencyPair
	for i, x := range []*Synthetic{a, b} {
		f.Opportunity[0]++
		f.Auction[0]++
		f.Hold = sha256.Sum256([]byte{id, byte(i)})
		must(t, x.GrantFrequency(ctx, f))
		s, e := x.FrequencyScope(f)
		must(t, e)
		port, server, client := pinnedPeer(t, s, i == 1, "DSP", "DSPFrequency", "", sha256.Sum256([]byte(f.body(s))), f.Hold, f.Until.UnixMicro())
		p.peer[i], e = x.bindFrequency(f, port, server.Leaf, client)
		must(t, e)
		d, sig, e := x.Issue(ctx, s)
		must(t, e)
		p.u[i], e = x.Admit(ctx, s, d, sig)
		must(t, e)
	}
	results := make(chan error, 2)
	for i, o := range p.peer {
		go func() { results <- o.a.Finalize(ctx, p.u[i]) }()
	}
	first, second := <-results, <-results
	must(t, first)
	must(t, second)
	if p.peer[0].Send(ctx, p.u[1]) == nil {
		t.Fatal("cross-ticket send")
	}
	return p
}

func (p frequencyPair) withdraw(t *testing.T, states [2]string) {
	t.Helper()
	ctx := t.Context()
	a := p.peer[0].a
	must(t, a.BeginDeny(ctx, p.u[0].expected.SubjectRef))
	for i, o := range p.peer {
		s := p.u[i].expected
		var state string
		must(t, o.a.db.QueryRowContext(ctx, `SELECT handoff_state FROM synthetic_frequency_drain WHERE tenant=? AND subject_ref=? AND deny_epoch=? AND scope_ticket=?`, s.Tenant, s.SubjectRef, s.DenyEpoch+1, ticket(s)).Scan(&state))
		if state != states[i] || o.a.Finalize(ctx, p.u[i]) == nil || o.Send(ctx, p.u[i]) == nil {
			t.Fatal("withdrawn", i, state)
		}
		if !errors.Is(o.completeFrequency(ctx, s), ErrPending) {
			t.Fatal("close alone drained", i)
		}
	}
}

func TestFrequencyPairLost(t *testing.T) {
	ctx := t.Context()
	p := newFrequencyPair(t, 91)
	results := [2]chan error{make(chan error, 1), make(chan error, 1)}
	for i, o := range p.peer {
		go func() { results[i] <- o.Send(ctx, p.u[i]) }()
	}
	first, second := <-results[0], <-results[1]
	must(t, first)
	if !errors.Is(second, ErrPending) {
		t.Fatal("expected lost POST reply", second)
	}
	p.withdraw(t, [2]string{"delivered", "sending"})
	s := p.u[1].expected
	if p.peer[0].Reconcile(ctx, s) == nil || p.peer[1].a.Cancel(ctx, s) == nil {
		t.Fatal("false receipt")
	}
	must(t, p.peer[1].Reconcile(ctx, s))
	must(t, p.peer[1].Reconcile(ctx, s))
	must(t, p.peer[0].completeFrequency(ctx, p.u[0].expected))
}

func TestFrequencyPairPending(t *testing.T) {
	ctx := t.Context()
	p := newFrequencyPair(t, 92)
	a := p.peer[0].a
	must(t, a.transition(ctx, p.u[0], true))
	p.withdraw(t, [2]string{"sending", "ready"})
	must(t, p.peer[1].a.Cancel(ctx, p.u[1].expected))
	s := p.u[0].expected
	if a.Cancel(ctx, s) == nil || !errors.Is(p.peer[0].Reconcile(ctx, s), ErrPending) {
		t.Fatal("unknown cancelled")
	}
	fresh := replica(t, s, a.authority.key)
	must(t, fresh.Recover(ctx))
	if done, e := fresh.Drained(ctx, s.SubjectRef); done || e != nil {
		t.Fatal("unknown drained", e)
	}
}

func TestFrequencyPairBound(t *testing.T) {
	ctx := t.Context()
	a, b, f := frequencyFixture(t)
	f.Subject[0] = 93
	s, e := a.FrequencyScope(f)
	must(t, e)
	for range 19 {
		must(t, a.GrantFrequency(ctx, f))
		f.Hold[0]++
		f.Opportunity[0]++
	}
	next := f
	next.Hold[0]++
	next.Opportunity[0]++
	start := make(chan struct{})
	registered := make(chan error, 2)
	go func() { <-start; registered <- a.GrantFrequency(ctx, f) }()
	go func() { <-start; registered <- b.GrantFrequency(ctx, next) }()
	close(start)
	x, y := <-registered, <-registered
	if (x == nil) == (y == nil) || !errors.Is(errors.Join(x, y), ErrDenied) {
		t.Fatal("last grant race", x, y)
	}
	if a.GrantFrequency(ctx, f) == nil || a.GrantFrequency(ctx, next) == nil {
		t.Fatal("21st registration accepted")
	}
	d, sig, e := a.Issue(ctx, s)
	must(t, e)
	u, e := b.Admit(ctx, s, d, sig)
	must(t, e)
	must(t, b.Finalize(ctx, u))
	must(t, b.Cancel(ctx, s))
}

func TestFrequencyPairRace(t *testing.T) {
	ctx := t.Context()
	a, b, f := frequencyFixture(t)
	f.Subject[0] = 94
	var grants [2]Admission
	for i := range grants {
		f.Opportunity[0]++
		f.Hold[0]++
		must(t, a.GrantFrequency(ctx, f))
		s, e := a.FrequencyScope(f)
		must(t, e)
		d, sig, e := a.Issue(ctx, s)
		must(t, e)
		grants[i], e = b.Admit(ctx, s, d, sig)
		must(t, e)
	}
	must(t, a.Finalize(ctx, grants[0]))
	sub := grants[0].expected.SubjectRef
	start := make(chan struct{})
	claim, final, deny := make(chan error, 1), make(chan error, 1), make(chan error, 1)
	go func() { <-start; claim <- a.transition(ctx, grants[0], true) }()
	go func() { <-start; final <- b.Finalize(ctx, grants[1]) }()
	go func() { <-start; deny <- b.BeginDeny(ctx, sub) }()
	close(start)
	c, ferr, de := <-claim, <-final, <-deny
	must(t, de)
	want := [2]string{"ready", "absent"}
	if c == nil {
		want[0] = "sending"
	} else if !errors.Is(c, ErrDenied) {
		t.Fatal(c)
	}
	if ferr == nil {
		want[1] = "ready"
	} else if !errors.Is(ferr, ErrDenied) {
		t.Fatal(ferr)
	}
	for i, u := range grants {
		var snapshot, current string
		must(t, a.db.QueryRowContext(ctx, `SELECT COALESCE(d.handoff_state,'absent'),COALESCE(h.state,'absent')
 FROM synthetic_frequency_drain d LEFT JOIN synthetic_handoff h
 ON h.tenant=d.tenant AND h.subject_ref=d.subject_ref AND h.ticket=d.scope_ticket
 WHERE d.tenant=? AND d.subject_ref=? AND d.scope_ticket=? AND d.deny_epoch=?`, u.expected.Tenant, sub, ticket(u.expected), u.expected.DenyEpoch+1).Scan(&snapshot, &current))
		if snapshot != want[i] || current != snapshot || a.transition(ctx, u, true) == nil || b.Finalize(ctx, u) == nil {
			t.Fatal(i, snapshot, current, want)
		}
	}
	t.Log("withdrawal manifest", want)
}
