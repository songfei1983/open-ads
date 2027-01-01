//go:build consentlive && frequencylive

package consent

import (
	"github.com/songfei1983/open-ads/identity"
	"testing"
	"time"
)

func frequencyFixture(t *testing.T) (*Synthetic, *Synthetic, Frequency) {
	t.Helper()
	s, _, k := fixture(t)
	s.Tenant = "frequency-test"
	a, b := replica(t, s, k), replica(t, s, k)
	must(t, a.Recover(t.Context()))
	return a, b, Frequency{Hold: [32]byte{77}, Subject: [32]byte{1}, Seat: [16]byte{2}, Opportunity: [16]byte{3}, Auction: [16]byte{4}, Imp: [16]byte{5}, Generation: 6, Policy: 7, Revision: 8, Epoch: 9, Until: time.Now().UTC().Add(40 * time.Second).Truncate(time.Microsecond)}
}

func TestFrequencyGrant(t *testing.T) {
	ctx := t.Context()
	a, b, f := frequencyFixture(t)
	s, err := a.FrequencyScope(f)
	must(t, err)
	requireDenied(t, a, s)
	if a.Provision(ctx, s, f.Until) == nil {
		t.Fatal("lookup provision")
	}
	must(t, a.GrantFrequency(ctx, f))
	d, sig, err := a.Issue(ctx, s)
	must(t, err)
	for _, purpose := range []string{"audience_lookup", "audience_disclosure", "measurement", "brand_disclosure", "attribution"} {
		wrong := s
		wrong.Purpose = purpose
		rejectFrequency(t, b, wrong, d, sig)
	}
	wrong := s
	wrong.Tenant = "other"
	rejectFrequency(t, b, wrong, d, sig)
	wrong = s
	wrong.NormalizedDigest = s.SubjectRef
	rejectFrequency(t, b, wrong, d, sig)
	for _, change := range []func(*Frequency){
		func(x *Frequency) { x.Hold[0]++ }, func(x *Frequency) { x.Seat[0]++ }, func(x *Frequency) { x.Subject[0]++ }, func(x *Frequency) { x.Opportunity[0]++ },
		func(x *Frequency) { x.Auction[0]++ }, func(x *Frequency) { x.Imp[0]++ }, func(x *Frequency) { x.Generation++ },
		func(x *Frequency) { x.Policy++ }, func(x *Frequency) { x.Revision++ }, func(x *Frequency) { x.Epoch++ }, func(x *Frequency) { x.Until = x.Until.Add(time.Microsecond) },
	} {
		other := f
		change(&other)
		alt, e := a.FrequencyScope(other)
		must(t, e)
		rejectFrequency(t, b, alt, d, sig)
	}
	u, err := b.Admit(ctx, s, d, sig)
	must(t, err)
	b.authority.now = func() time.Time { return d.ExpiresAt }
	requireDenied(t, b, s)
	if b.Finalize(ctx, u) == nil {
		t.Fatal("expiry")
	}
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	if a.Finalize(ctx, u) == nil {
		t.Fatal("withdrawn")
	}
	requireDenied(t, a, s)
	f.Opportunity[0]++
	if a.GrantFrequency(ctx, f) == nil {
		t.Fatal("regrant")
	}
}

func rejectFrequency(t *testing.T, b *Synthetic, s identity.ConsentScope, d identity.ConsentDecision, sig []byte) {
	t.Helper()
	requireDenied(t, b, s)
	if _, err := b.Admit(t.Context(), s, d, sig); err == nil {
		t.Fatal("scope mismatch")
	}
}

func TestFrequencyFence(t *testing.T) {
	ctx := t.Context()
	a, b, f := frequencyFixture(t)
	f.Subject[0] = 9
	s, err := a.FrequencyScope(f)
	must(t, err)
	must(t, a.GrantFrequency(ctx, f))
	d, sig, err := a.Issue(ctx, s)
	must(t, err)
	u, err := b.Admit(ctx, s, d, sig)
	must(t, err)
	must(t, b.Finalize(ctx, u))
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	if b.transition(ctx, u, true) == nil {
		t.Fatal("claim after deny")
	}
	must(t, b.Cancel(ctx, s))
	requireDenied(t, b, s)
}

func TestFrequencyRestart(t *testing.T) {
	a, _, f := frequencyFixture(t)
	s, err := a.FrequencyScope(f)
	must(t, err)
	var denied bool
	must(t, a.db.QueryRowContext(t.Context(), "SELECT denied FROM synthetic_consent WHERE tenant=? AND subject_ref=?", s.Tenant, s.SubjectRef).Scan(&denied))
	if !denied || a.GrantFrequency(t.Context(), f) == nil {
		t.Fatal("lost withdrawal")
	}
	requireDenied(t, a, s)
}

func TestFrequencyInvalid(t *testing.T) {
	a, _, f := frequencyFixture(t)
	for _, change := range []func(*Frequency){
		func(x *Frequency) { x.Seat = [16]byte{} }, func(x *Frequency) { x.Subject = [32]byte{} }, func(x *Frequency) { x.Policy = 0 }, func(x *Frequency) { x.Until = time.Now().Add(-time.Second) },
	} {
		other := f
		change(&other)
		if a.GrantFrequency(t.Context(), other) == nil {
			t.Fatal("invalid grant")
		}
	}
}

func TestFrequencyPending(t *testing.T) {
	ctx := t.Context()
	a, b, f := frequencyFixture(t)
	f.Subject[0] = 12
	s, err := a.FrequencyScope(f)
	must(t, err)
	must(t, a.GrantFrequency(ctx, f))
	d, sig, err := a.Issue(ctx, s)
	must(t, err)
	u, err := b.Admit(ctx, s, d, sig)
	must(t, err)
	must(t, b.Finalize(ctx, u))
	must(t, a.transition(ctx, u, true))
	if b.transition(ctx, u, true) == nil {
		t.Fatal("duplicate claim")
	}
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	fresh := replica(t, s, a.authority.key)
	must(t, fresh.Recover(ctx))
	if !fresh.valid(u, d.ExpiresAt) {
		t.Fatal("negative control requires live signature")
	}
	rejectFrequency(t, fresh, s, d, sig)
	if fresh.Finalize(ctx, u) == nil || fresh.transition(ctx, u, true) == nil {
		t.Fatal("old ticket reopened")
	}
	if done, e := fresh.Drained(ctx, s.SubjectRef); e != nil || done {
		t.Fatal("unknown delivery drained", e)
	}
}
