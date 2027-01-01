//go:build consentlive && frequencylive

package consent

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestFrequencyMulti(t *testing.T) {
	ctx := t.Context()
	a, b, f := frequencyFixture(t)
	f.Subject[0] = 81
	must(t, a.GrantFrequency(ctx, f))
	next := f
	next.Opportunity[0]++
	next.Auction[0]++
	next.Hold[0]++
	next.Until = next.Until.Add(-time.Second)
	must(t, b.GrantFrequency(ctx, next))
	s, e := a.FrequencyScope(f)
	must(t, e)
	other, e := b.FrequencyScope(next)
	must(t, e)
	var first, second struct{ Ref string }
	must(t, json.Unmarshal([]byte(f.body(s)), &first))
	must(t, json.Unmarshal([]byte(next.body(other)), &second))
	if s.RequestBinding == other.RequestBinding || first.Ref == "" || first.Ref != second.Ref {
		t.Fatal("seat or binding")
	}
	d, sig, e := a.Issue(ctx, s)
	must(t, e)
	d2, sig2, e := b.Issue(ctx, other)
	must(t, e)
	if !d2.ExpiresAt.Equal(next.Until) {
		t.Fatal("wrong expiry")
	}
	if _, e = b.Admit(ctx, other, d, sig); e == nil {
		t.Fatal("cross opportunity")
	}
	u, e := a.Admit(ctx, other, d2, sig2)
	must(t, e)
	for _, q := range []string{"UPDATE synthetic_frequency_grant SET deny_epoch=deny_epoch+1", "DELETE FROM synthetic_frequency_grant"} {
		if _, err := b.db.ExecContext(ctx, q+" WHERE tenant=? AND subject_ref=? AND opportunity=?", s.Tenant, s.SubjectRef, f.Opportunity[:]); err == nil {
			t.Fatal("grant mutated")
		}
	}
	must(t, a.Finalize(ctx, u))
	must(t, b.Finalize(ctx, u))
	wrong := other
	wrong.Tenant = "other"
	requireDenied(t, b, wrong)
	must(t, b.BeginDeny(ctx, s.SubjectRef))
	rejectFrequency(t, a, s, d, sig)
	rejectFrequency(t, a, other, d2, sig2)
	next.Opportunity[0]++
	next.Hold[0]++
	if a.GrantFrequency(ctx, next) == nil {
		t.Fatal("resurrected")
	}
}

func TestFrequencyMultiConflict(t *testing.T) {
	ctx := t.Context()
	a, b, f := frequencyFixture(t)
	f.Subject[0] = 82
	must(t, a.GrantFrequency(ctx, f))
	if b.GrantFrequency(ctx, f) == nil {
		t.Fatal("duplicate")
	}
	for _, mutate := range []func(*Frequency){
		func(x *Frequency) { x.Seat[0]++ }, func(x *Frequency) { x.Revision++ }, func(x *Frequency) { x.Epoch++ },
		func(x *Frequency) { x.Policy++ }, func(x *Frequency) { x.Hold = f.Hold }, func(x *Frequency) { x.Opportunity = f.Opportunity },
		func(x *Frequency) { x.Until = x.Until.Add(time.Second) },
	} {
		x := f
		x.Opportunity[0]++
		x.Hold[0]++
		mutate(&x)
		if b.GrantFrequency(ctx, x) == nil {
			t.Fatal("scope conflict")
		}
		s, e := b.FrequencyScope(x)
		must(t, e)
		requireDenied(t, b, s)
	}
	s, e := a.FrequencyScope(f)
	must(t, e)
	d, sig, e := a.Issue(ctx, s)
	must(t, e)
	u, e := b.Admit(ctx, s, d, sig)
	must(t, e)
	must(t, a.Finalize(ctx, u))
	f.Opportunity[0]++
	f.Hold[0]++
	if b.GrantFrequency(ctx, f) == nil {
		t.Fatal("expanded after handoff")
	}
	must(t, a.Cancel(ctx, s))
}

func TestFrequencyMultiRace(t *testing.T) {
	ctx := t.Context()
	a, b, f := frequencyFixture(t)
	f.Subject[0] = 83
	must(t, a.GrantFrequency(ctx, f))
	s, e := a.FrequencyScope(f)
	must(t, e)
	d, sig, e := a.Issue(ctx, s)
	must(t, e)
	u, e := b.Admit(ctx, s, d, sig)
	must(t, e)
	f.Opportunity[0]++
	f.Hold[0]++
	start := make(chan struct{})
	appendResult, finalResult := make(chan error, 1), make(chan error, 1)
	go func() { <-start; appendResult <- a.GrantFrequency(ctx, f) }()
	go func() { <-start; finalResult <- b.Finalize(ctx, u) }()
	close(start)
	added, finalized := <-appendResult, <-finalResult
	must(t, finalized)
	// Expansion can win before Finalize, never after the first handoff.
	var n int
	must(t, a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_frequency_grant WHERE tenant=? AND subject_ref=?", s.Tenant, s.SubjectRef).Scan(&n))
	if (added == nil && n != 2) || (added != nil && n != 1) {
		t.Fatal("grant set", n, added)
	}
	f.Opportunity[0]++
	f.Hold[0]++
	if a.GrantFrequency(ctx, f) == nil {
		t.Fatal("late expansion")
	}
	must(t, b.Cancel(ctx, s))
	must(t, b.BeginDeny(ctx, s.SubjectRef))
	requireDenied(t, a, s)
}

func TestFrequencyMultiFence(t *testing.T) {
	ctx := t.Context()
	a, b, f := frequencyFixture(t)
	f.Subject[0] = 84
	if a.GrantFrequency(ctx, Frequency{}) == nil {
		t.Fatal("invalid")
	}
	f.Until = time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	if a.GrantFrequency(ctx, f) == nil {
		t.Fatal("expired")
	}
	f.Until = time.Now().UTC().Add(40 * time.Second).Truncate(time.Microsecond)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if a.GrantFrequency(cancelled, f) == nil {
		t.Fatal("cancelled")
	}
	must(t, a.GrantFrequency(ctx, f))
	s, e := a.FrequencyScope(f)
	must(t, e)
	f.Opportunity[0]++
	f.Hold[0]++
	must(t, b.GrantFrequency(ctx, f))
	other, e := b.FrequencyScope(f)
	must(t, e)
	// Force the committed request phase before tombstone propagation.
	_, e = a.db.ExecContext(ctx, "UPDATE synthetic_consent SET deny_requested=1 WHERE tenant=? AND subject_ref=?", s.Tenant, s.SubjectRef)
	must(t, e)
	requireDenied(t, b, s)
	requireDenied(t, b, other)
	f.Opportunity[0]++
	f.Hold[0]++
	if b.GrantFrequency(ctx, f) == nil {
		t.Fatal("pending withdrawal")
	}
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	fresh := replica(t, s, a.authority.key)
	must(t, fresh.Recover(ctx))
	requireDenied(t, fresh, s)
	requireDenied(t, fresh, other)
	var count int
	must(t, fresh.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM synthetic_consent c JOIN synthetic_frequency_grant g USING(tenant,subject_ref)
 WHERE c.tenant=? AND c.subject_ref=? AND c.denied=1 AND c.deny_epoch=g.deny_epoch+1`, s.Tenant, s.SubjectRef).Scan(&count))
	if count != 2 {
		t.Fatal("epoch mismatch")
	}
}

func TestFrequencyMultiDrain(t *testing.T) {
	ctx := t.Context()
	a, b, f := frequencyFixture(t)
	f.Subject[0] = 85
	must(t, a.GrantFrequency(ctx, f))
	s, e := a.FrequencyScope(f)
	must(t, e)
	f.Opportunity[0]++
	f.Hold[0]++
	must(t, b.GrantFrequency(ctx, f))
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	must(t, b.BeginDeny(ctx, s.SubjectRef))
	if done, err := b.Drained(ctx, s.SubjectRef); err != nil || done {
		t.Fatal("missing ticket confirmations reported drained", err)
	}
	second, e := b.FrequencyScope(f)
	must(t, e)
	fresh := replica(t, s, a.authority.key)
	must(t, fresh.Recover(ctx))
	var count int
	must(t, fresh.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM synthetic_frequency_drain d
 JOIN synthetic_frequency_grant g USING(tenant,subject_ref,opportunity,scope_ticket)
 WHERE d.tenant=? AND d.subject_ref=? AND d.deny_epoch=g.deny_epoch+1
 AND d.scope_ticket IN (?,?) AND d.handoff_state IS NULL`, s.Tenant, s.SubjectRef, ticket(s), ticket(second)).Scan(&count))
	if count != 2 {
		t.Fatal("incomplete manifest")
	}
	if done, err := fresh.Drained(ctx, s.SubjectRef); err != nil || done {
		t.Fatal("recovery bypassed close")
	}
}
