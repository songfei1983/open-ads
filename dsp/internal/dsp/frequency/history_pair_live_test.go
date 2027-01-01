//go:build frequencylive && frequencypair && budgetpair

package frequency

import (
	"database/sql"
	"errors"
	"fmt"
	p "github.com/songfei1983/open-ads/identity/frequencyproof"
	"testing"
	"time"
)

func hotBook(t *testing.T, db *sql.DB, r Request, h hotView) [32]byte {
	t.Helper()
	id, e := reservePlan(t.Context(), db, r, r.Earliest, hotPermit{permitFixture(t, db, r), h})
	if e != nil {
		t.Fatal(e)
	}
	return id
}
func newView(t *testing.T, db *sql.DB, r Request) hotView {
	t.Helper()
	h, e := rebuildHot(t.Context(), db, hotClient(t), r, r.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	return h
}
func terminalFor(t *testing.T, r Request, id [32]byte, mode string) signedAuthority {
	route := p.Route{Issuer: p.ID{1}, Seat: p.ID{2}, Tenant: r.Tenant, Opportunity: r.Opportunity, Auction: r.Auction, Imp: r.Imp, Bid: r.Bid.Bid, Hold: id, Generation: r.Generation, Policy: r.PolicyVersion, Latest: r.Earliest.UnixNano(), Upper: r.Deadline.Add(r.Skew).UnixNano()}
	return pairIssuer(t, r, route, mode)
}
func applyTwice(t *testing.T, a signedAuthority, want string) outcome {
	t.Helper()
	f, ok := p.Verify(a.key, a.scope, a.packet)
	if !ok {
		t.Fatal("terminal signature")
	}
	consume := func() outcome {
		out, e := (settler{liveDB(t), a}).consume(t.Context(), a.request, ID(f.Event))
		if e != nil || out.Phase != want {
			t.Fatal(out, e)
		}
		return out
	}
	first := consume()
	if consume() != first {
		t.Fatal("unstable replay")
	}
	return first
}
func laterRequest(r Request, i byte) Request {
	q := opportunity(r, i)
	q.Earliest = r.Deadline.Add(2 * time.Minute)
	q.Deadline = q.Earliest.Add(time.Minute)
	return q
}
func TestHotSignedRelease(t *testing.T) {
	db := liveDB(t)
	r := seed(t, db, 171)
	h := newView(t, db, r)
	var evidence [3]signedAuthority
	for i, mode := range []string{"absent", "accepted", "accepted:1"} {
		q := opportunity(r, byte(10+i))
		evidence[i] = terminalFor(t, q, hotBook(t, db, q, h), mode)
	}
	next := laterRequest(r, 20)
	fourth := permitFixture(t, db, next)
	// Deliver the signed absence last: two commits and one unknown still block.
	for _, i := range []int{1, 2, 0} {
		a := evidence[i]
		if _, err := rebuildHot(t.Context(), db, hotClient(t), next, next.Earliest); !errors.Is(err, errCapacity) {
			t.Fatal("unresolved", err)
		}
		if _, err := reservePlan(t.Context(), db, next, next.Earliest, hotPermit{fourth, h}); !errors.Is(err, errCapacity) {
			t.Fatal("fourth", err)
		}
		phase := "committed"
		if i == 0 {
			phase = "released"
		}
		applyTwice(t, a, phase)
	}
	assertWindows(t, db, r, 6, 0)
	permitRow(t, db, next, fourth, false, false)
	if _, err := reservePlan(t.Context(), db, next, next.Earliest, hotPermit{fourth, newView(t, db, next)}); err != nil {
		t.Fatal(err)
	}
	permitRow(t, db, next, fourth, true, false)
	countRows(t, db, r, 4, 21)
}
func TestHotSignedCorrection(t *testing.T) {
	db := liveDB(t)
	r := seed(t, db, 172)
	a := terminalFor(t, r, hotBook(t, db, r, newView(t, db, r)), "accepted")
	// Deliberately inject only the erroneous release at the DSP verifier port.
	fault := trustedFixture{}
	id := fault.add(t, r, 77, noAcceptance, r.Deadline.Add(r.Skew))
	if x, e := (settler{db, fault}).consume(t.Context(), r, id); e != nil || x.Phase != "released" {
		t.Fatal(x, e)
	}
	for i := range 3 {
		q := laterRequest(r, byte(15+i))
		signed := terminalFor(t, q, hotBook(t, db, q, newView(t, db, q)), fmt.Sprintf("accepted:%d", i+1))
		applyTwice(t, signed, "committed")
	}
	assertWindows(t, db, r, 9, 0)
	out := applyTwice(t, a, "committed")
	if !out.Frozen || !out.Correction || out.MaxOverage != 1 {
		t.Fatal(out)
	}
	assertWindows(t, db, r, 12, 1)
	checkOverage(t, db, r)
	q := laterRequest(r, 20)
	if _, e := rebuildHot(t.Context(), db, hotClient(t), q, q.Earliest); !errors.Is(e, ErrPlan) {
		t.Fatal("frozen", e)
	}
}
