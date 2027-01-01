//go:build consentlive && frequencylive

package consent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"testing"

	"github.com/songfei1983/open-ads/identity"
)

func closePeer(t *testing.T, a *Synthetic, f Frequency, conflict bool) (*Outbound, identity.ConsentScope) {
	s, e := a.FrequencyScope(f)
	must(t, e)
	digest := sha256.Sum256([]byte(f.body(s)))
	if conflict {
		digest[0]++
	}
	port, server, client := pinnedPeer(t, s, false, "DSP", "DSPFrequency", "", digest, f.Hold, f.Until.UnixMicro())
	o, e := a.bindFrequency(f, port, server.Leaf, client)
	must(t, e)
	return o, s
}
func TestFrequencyCloseConflict(t *testing.T) {
	ctx := t.Context()
	a, _, f := frequencyFixture(t)
	f.Subject[0] = 86
	good, s := closePeer(t, a, f, false)
	bad, _ := closePeer(t, a, f, true)
	must(t, a.GrantFrequency(ctx, f))
	d, sig, e := a.Issue(ctx, s)
	must(t, e)
	u, e := a.Admit(ctx, s, d, sig)
	must(t, e)
	must(t, a.Finalize(ctx, u))
	must(t, good.Send(ctx, u))
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	req, e := http.NewRequestWithContext(ctx, http.MethodPut, bad.base+hex.EncodeToString(ticket(s)), nil)
	must(t, e)
	res, e := bad.client.Do(req)
	must(t, e)
	must(t, res.Body.Close())
	if res.StatusCode != 409 || res.Header.Get("X-Closed-ID") != "" {
		t.Fatal("conflicting close", res.StatusCode)
	}
}

type lostClose struct {
	http.RoundTripper
	seen bool
}

func (l *lostClose) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, e := l.RoundTripper.RoundTrip(req)
	if e != nil {
		return nil, e
	}
	l.seen = resp.StatusCode == 204 && resp.Header.Get("X-Closed-ID") != ""
	return nil, errors.Join(errors.New("discard close response"), resp.Body.Close())
}

func TestFrequencyMultiAck(t *testing.T) {
	ctx := t.Context()
	a, b, f := frequencyFixture(t)
	f.Subject[0] = 87
	must(t, a.GrantFrequency(ctx, f))
	x, s := closePeer(t, a, f, false)
	f.Opportunity[0]++
	f.Hold[0]++
	must(t, b.GrantFrequency(ctx, f))
	y, q := closePeer(t, b, f, false)
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	negativeAck(t, x, s)
	wrong := s
	wrong.DenyEpoch--
	other := s
	other.Tenant = "another"
	for _, bad := range []identity.ConsentScope{wrong, q, other} {
		if x.closeFrequency(ctx, bad) == nil {
			t.Fatal("scope")
		}
	}
	if !errors.Is(x.completeFrequency(ctx, s), ErrPending) {
		t.Fatal("partial completion")
	}
	must(t, x.closeFrequency(ctx, s))
	drained(t, b, s, false)
	loss := &lostClose{RoundTripper: y.client.Transport}
	y.client.Transport = loss
	if !errors.Is(y.closeFrequency(ctx, q), ErrPending) || !loss.seen {
		t.Fatal("lost close")
	}
	drained(t, a, s, false)
	y.client.Transport = loss.RoundTripper
	must(t, y.closeFrequency(ctx, q))
	fresh := replica(t, s, a.authority.key)
	must(t, fresh.Recover(ctx))
	drained(t, fresh, s, true)
	must(t, x.completeFrequency(ctx, s))
	var count int
	must(t, fresh.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_frequency_ack WHERE tenant=? AND subject_ref=? AND deny_epoch=?", s.Tenant, s.SubjectRef, s.DenyEpoch+1).Scan(&count))
	if count != 2 {
		t.Fatal("wrong confirmation count")
	}
}

// Neither a failed database write nor a stale subject lock may produce a row.
func negativeAck(t *testing.T, x *Outbound, s identity.ConsentScope) {
	t.Helper()
	ctx := t.Context()
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	wrong := s
	wrong.DenyEpoch--
	if x.a.recordClose(stopped, s) == nil || x.a.recordClose(ctx, wrong) == nil {
		t.Fatal("untrusted close")
	}
	_, err := x.a.db.ExecContext(ctx, "CREATE TRIGGER reject_frequency_ack BEFORE INSERT ON synthetic_frequency_ack FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='ack failure'")
	must(t, err)
	result := x.closeFrequency(ctx, s)
	_, err = x.a.db.ExecContext(ctx, "DROP TRIGGER reject_frequency_ack")
	must(t, err)
	if !errors.Is(result, ErrPending) {
		t.Fatal("failed write reported closed")
	}
	var count int
	must(t, x.a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_frequency_ack WHERE tenant=? AND subject_ref=?", s.Tenant, s.SubjectRef).Scan(&count))
	if count != 0 {
		t.Fatal("partial commit")
	}
	drained(t, x.a, s, false)
}
