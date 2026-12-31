//go:build frequencylive

package frequency

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func permitFixture(t *testing.T, db *sql.DB, r Request) permit {
	t.Helper()
	plan, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	hold := receiptID(r, plan)
	v := permit{ticket: sha256.Sum256(hold[:]), binding: sha256.Sum256([]byte("synthetic trusted binding"))}
	digest := v.digest(r.Subject)
	execLive(t, db, "INSERT INTO frequency_inbox(tenant,ticket,digest,received,closed,hold_digest,until_us) VALUES(?,?,?,1,0,?,?)", fmt.Sprintf("%x", r.Tenant), fmt.Sprintf("%x", v.ticket), digest[:], hold[:], time.Now().Add(time.Minute).UnixMicro())
	return v
}
func permitRow(t *testing.T, db *sql.DB, r Request, v permit, used, closed bool) {
	t.Helper()
	var u, c bool
	e := db.QueryRowContext(t.Context(), "SELECT consumed,closed FROM frequency_inbox WHERE tenant=? AND ticket=?", fmt.Sprintf("%x", r.Tenant), fmt.Sprintf("%x", v.ticket)).Scan(&u, &c)
	if e != nil || u != used || c != closed {
		t.Fatal(u, c, e)
	}
}
func TestPermitGate(t *testing.T) {
	db, peer := liveDB(t), liveDB(t)
	ctx := t.Context()
	r := seed(t, db, 82)
	v := permitFixture(t, db, r)
	deny := func(q Request, p permit) {
		t.Helper()
		if id, e := p.reserve(ctx, peer, q, q.Earliest); e == nil || id != ([32]byte{}) {
			t.Fatal("untrusted reserve")
		}
	}
	bad := v
	bad.binding[0]++
	deny(r, bad)
	bad = v
	bad.ticket[0]++
	deny(r, bad)
	q := r
	q.Bid.Bid[0]++
	deny(q, v)
	q = r
	q.Grace++
	deny(q, v)
	q = r
	q.Skew++
	q.Earliest = q.Earliest.Add(time.Nanosecond)
	q.Deadline = q.Deadline.Add(-time.Nanosecond)
	deny(q, v)
	permitRow(t, db, r, v, false, false)
	countRows(t, db, r, 0, 0)
	done := make(chan error, 2)
	for _, pool := range []*sql.DB{db, peer} {
		go func() { _, err := v.reserve(ctx, pool, r, r.Earliest); done <- err }()
	}
	first, second := <-done, <-done
	if (first == nil) == (second == nil) {
		t.Fatal("expected exactly one")
	}
	permitRow(t, db, r, v, true, false)
	countRows(t, db, r, 1, 6)
	deny(r, v)
}
func TestPermitCommit(t *testing.T) {
	for i, after := range []bool{false, true} {
		db := liveDB(t)
		r := seed(t, db, byte(83+i))
		want, n := "unknown", 0
		if after {
			r = opportunity(r, 12)
			want, n = "held", 1
		}
		v := permitFixture(t, db, r)
		var fired atomic.Bool
		id, err := v.reserve(t.Context(), commitDB(t, after, &fired), r, r.Earliest)
		if err == nil || id != ([32]byte{}) || !fired.Load() {
			t.Fatal("fault not observed")
		}
		waitForGuard(t, db, r)
		inspectChild(t, r, want)
		permitRow(t, db, r, v, after, false)
		countRows(t, db, r, n, n*6)
	}
}

// Ungated accounting is only available to the original isolated unit harness.
func reserve(ctx context.Context, db *sql.DB, r Request, now time.Time) ([32]byte, error) {
	return reservePlan(ctx, db, r, now, accountingOnly{})
}

type accountingOnly struct{}

func (accountingOnly) replay(id [32]byte) ([32]byte, error)                      { return id, nil }
func (accountingOnly) consume(context.Context, *sql.Tx, Request, [32]byte) error { return nil }

// Pause after the real receipt update, while the transaction holds both locks.
type pausedPermit struct {
	permit
	locked, release chan struct{}
}

func (v pausedPermit) consume(ctx context.Context, tx *sql.Tx, r Request, id [32]byte) error {
	if e := v.permit.consume(ctx, tx, r, id); e != nil {
		return e
	}
	close(v.locked)
	select {
	case <-v.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

const closeSQL = "UPDATE frequency_inbox SET closed=1 WHERE tenant=? AND ticket=?"

func TestPermitClose(t *testing.T) {
	db, peer := liveDB(t), liveDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r := seed(t, db, 85)
	v := permitFixture(t, db, r)
	tenant, key := fmt.Sprintf("%x", r.Tenant), fmt.Sprintf("%x", v.ticket)
	stop := pausedPermit{v, make(chan struct{}), make(chan struct{})}
	done := make(chan error, 1)
	go func() { _, err := reservePlan(ctx, db, r, r.Earliest, stop); done <- err }()
	select {
	case <-stop.locked:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	limited, end := context.WithTimeout(ctx, 150*time.Millisecond)
	defer end()
	if _, err := peer.ExecContext(limited, closeSQL, tenant, key); err == nil || limited.Err() == nil {
		t.Fatal("close crossed hold lock", err)
	}
	close(stop.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	execLive(t, peer, closeSQL, tenant, key)
	permitRow(t, peer, r, v, true, true)
	if _, e := v.reserve(ctx, db, r, r.Earliest); e == nil {
		t.Fatal("replay after close")
	}
	countRows(t, peer, r, 1, 6)
}
func TestPermitCloseFirst(t *testing.T) {
	db, peer := liveDB(t), liveDB(t)
	r := seed(t, db, 86)
	v := permitFixture(t, db, r)
	tx, e := db.BeginTx(t.Context(), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			t.Error(err)
		}
	}()
	if _, e = tx.ExecContext(t.Context(), closeSQL, fmt.Sprintf("%x", r.Tenant), fmt.Sprintf("%x", v.ticket)); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	if _, e = v.reserve(ctx, peer, r, r.Earliest); e == nil || ctx.Err() == nil {
		t.Fatal("reserve crossed close lock", e)
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	if _, e = v.reserve(t.Context(), peer, r, r.Earliest); e == nil {
		t.Fatal("closed receipt")
	}
	permitRow(t, db, r, v, false, true)
	countRows(t, db, r, 0, 0)
}
func TestPermitExpired(t *testing.T) {
	db := liveDB(t)
	r := seed(t, db, 87)
	v := permitFixture(t, db, r)
	execLive(t, db, "UPDATE frequency_inbox SET until_us=1 WHERE tenant=?", fmt.Sprintf("%x", r.Tenant))
	for _, g := range []permit{v, {}} {
		if _, err := g.reserve(t.Context(), db, r, r.Earliest); err == nil {
			t.Fatal("expired or empty")
		}
	}
	permitRow(t, db, r, v, false, false)
	countRows(t, db, r, 0, 0)
}
