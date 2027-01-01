//go:build frequencylive && budgetpair

package frequency

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestPreparedPair(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	base := budgetRequest(t, db)
	r, err := prepare(ctx, db, base, 7)
	if err != nil || r.Bid.Bid == base.Bid.Bid {
		t.Fatal("missing independent bid", err)
	}
	if _, e := prepare(ctx, db, base, 7); e == nil {
		t.Fatal("replaced opportunity")
	}
	c := budgetPair(t, db, r, true)
	v := permitFixture(t, db, r)
	bad := v
	bad.binding[0]++
	wrong := r
	wrong.Bid.Bid[0]++
	if c.enterPrepared(ctx, r, bad, 7) != observeOnly || c.enterPrepared(ctx, r, v, 8) != observeOnly || c.enterPrepared(ctx, wrong, v, 7) != observeOnly {
		t.Fatal("misbound admission")
	}
	balances(t, c, r, 100)
	if c.enterPrepared(ctx, r, v, 7) != dualReady {
		t.Fatal("pair failed")
	}
	if c.enterPrepared(ctx, r, v, 7) != observeOnly {
		t.Fatal("replay")
	}
	balances(t, c, r, 93)
	if !c.observed(ctx, r, v, 7) {
		t.Fatal("missing budget receipt")
	}
	wrong.Earliest = wrong.Earliest.Add(time.Nanosecond)
	if c.observed(ctx, wrong, v, 7) || c.observed(ctx, r, bad, 7) {
		t.Fatal("unbound observation")
	}
}

func TestPreparedCommitLoss(t *testing.T) {
	for _, after := range []bool{false, true} {
		db := liveDB(t)
		ctx := t.Context()
		r, err := prepare(ctx, db, budgetRequest(t, db), 7)
		if err != nil {
			t.Fatal(err)
		}
		v := permitFixture(t, db, r)
		var fired atomic.Bool
		c := budgetPair(t, commitDB(t, after, &fired), r, true)
		if c.enterPrepared(ctx, r, v, 7) != observeOnly || !fired.Load() {
			t.Fatal("unknown admitted")
		}
		waitForGuard(t, db, r)
		observeAttempt(t, r, observeOnly)
		fresh := budgetPair(t, liveDB(t), r, false)
		if fresh.observed(ctx, r, v, 7) != after {
			t.Fatal("wrong commit observation")
		}
		permitRow(t, db, r, v, after, false)
		balances(t, c, r, 93)
	}
}

func TestPreparedClosed(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	base := budgetRequest(t, db)
	if _, err := prepare(ctx, db, base, 0); err == nil {
		t.Fatal("zero risk")
	}
	r, err := prepare(ctx, db, base, 7)
	if err != nil {
		t.Fatal(err)
	}
	v := permitFixture(t, db, r)
	c := budgetPair(t, db, r, true)
	execLive(t, db, closeSQL, fmt.Sprintf("%x", r.Tenant), fmt.Sprintf("%x", v.ticket))
	if c.enterPrepared(ctx, r, v, 7) != observeOnly || c.enterPrepared(ctx, r, permit{}, 7) != observeOnly || c.observed(ctx, badTenant(r), v, 7) {
		t.Fatal("closed or foreign")
	}
	balances(t, c, r, 100)
	countRows(t, db, r, 0, 0)
}

func TestPreparedCapacity(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	r, err := prepare(ctx, db, budgetRequest(t, db), 7)
	if err != nil {
		t.Fatal(err)
	}
	for i := byte(10); i < 13; i++ {
		book(t, db, opportunity(r, i))
	}
	v := permitFixture(t, db, r)
	c := budgetPair(t, db, r, true)
	if c.enterPrepared(ctx, r, v, 7) != compensationCandidate || c.observed(ctx, r, v, 7) {
		t.Fatal("capacity not sealed")
	}
	observeAttempt(t, r, compensationCandidate)
	balances(t, c, r, 93)
}
