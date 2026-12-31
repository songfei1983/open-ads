//go:build frequencylive

package frequency

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

type trustedFixture map[ID]statement

func (f trustedFixture) verified(_ context.Context, hold [32]byte, id ID) (statement, error) {
	s, ok := f[id]
	if !ok || hold != s.Hold {
		return statement{}, ErrPlan
	}
	return s, nil
}

func (f trustedFixture) add(t *testing.T, r Request, id byte, k kind, at time.Time) ID {
	t.Helper()
	p, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	key := ID{id}
	f[key] = statement{receipt{Bid: r.Bid, Generation: r.Generation, Proof: key, Kind: k, At: at}, receiptID(r, p), [32]byte{id}}
	return key
}

func book(t *testing.T, db *sql.DB, r Request) {
	t.Helper()
	if _, err := reserve(t.Context(), db, r, r.Earliest); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalConsumption(t *testing.T) {
	db := liveDB(t)
	r := seed(t, db, 19)
	ctx := t.Context()
	a := trustedFixture{}
	s := settler{db, a}
	book(t, db, r)
	if _, err := s.consume(ctx, r, ID{99}); err == nil {
		t.Fatal("unverified release")
	}
	early := a.add(t, r, 8, noAcceptance, r.Deadline)
	if _, err := s.consume(ctx, r, early); err == nil {
		t.Fatal("before skew deadline")
	}
	later := opportunity(r, 10)
	later.Earliest = r.Deadline.Add(time.Hour)
	later.Deadline = later.Earliest.Add(time.Minute)
	if _, err := reserve(ctx, db, later, later.Earliest); !errors.Is(err, errCapacity) {
		t.Fatal(err)
	}
	event := a.add(t, r, 9, accepted, r.Deadline)
	out, err := s.consume(ctx, r, event)
	if err != nil || out.Phase != "committed" || out.Frozen {
		t.Fatal(out, err)
	}
	assertWindows(t, db, r, 3, 0)
	if again, e := s.consume(ctx, r, event); e != nil || out != again {
		t.Fatal("replay", e)
	}
	if _, e := s.consume(ctx, r, a.add(t, r, 11, noAcceptance, later.Earliest)); e == nil {
		t.Fatal("release after commit")
	}
	book(t, db, later)
	if _, e := s.consume(ctx, later, a.add(t, later, 9, accepted, later.Earliest)); e == nil {
		t.Fatal("cross hold event")
	}
}

func assertWindows(t *testing.T, db *sql.DB, r Request, used, over int) {
	t.Helper()
	var n, excess, wrong int
	err := db.QueryRowContext(t.Context(), `SELECT SUM(used),SUM(overage),SUM(used AND starts<>?) FROM fc_allocation WHERE tenant=?`, r.Deadline.Unix(), r.Tenant[:]).Scan(&n, &excess, &wrong)
	if err != nil || n != used || excess != over || wrong != 0 {
		t.Fatalf("%d/%d wrong=%d: %v", n, excess, wrong, err)
	}
}

func TestDurableCorrection(t *testing.T) {
	db := liveDB(t)
	r := seed(t, db, 20)
	ctx := t.Context()
	a := trustedFixture{}
	s := settler{db, a}
	book(t, db, r)
	absent := a.add(t, r, 1, noAcceptance, r.Deadline.Add(r.Skew))
	released, err := s.consume(ctx, r, absent)
	if err != nil || released.Phase != "released" {
		t.Fatal(err)
	}
	for i := range 3 {
		next := opportunity(r, byte(15+i))
		next.Earliest = r.Deadline.Add(2 * time.Second)
		next.Deadline = next.Earliest.Add(time.Minute)
		book(t, db, next)
		if _, e := s.consume(ctx, next, a.add(t, next, byte(20+i), accepted, next.Earliest)); e != nil {
			t.Fatal(e)
		}
	}
	assertWindows(t, db, r, 9, 0)
	event := a.add(t, r, 2, accepted, r.Deadline)
	out, err := s.consume(ctx, r, event)
	if err != nil || !out.Frozen || !out.Correction || out.MaxOverage != 1 {
		t.Fatal(out, err)
	}
	if original, e := s.consume(ctx, r, absent); e != nil || original != released {
		t.Fatal("original receipt", e)
	}
	if again, e := s.consume(ctx, r, event); e != nil || again != out {
		t.Fatal("correction replay", e)
	}
	if _, e := s.consume(ctx, r, a.add(t, r, 3, accepted, r.Deadline)); e == nil {
		t.Fatal("second event")
	}
	if _, e := reserve(ctx, db, opportunity(r, 50), r.Earliest); !errors.Is(e, ErrPlan) {
		t.Fatal("not frozen", e)
	}
	assertWindows(t, db, r, 12, 1)
}

func TestSettlementFence(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	r := seed(t, db, 21)
	a := trustedFixture{}
	s := settler{db, a}
	book(t, db, r)
	other := opportunity(r, 13)
	book(t, db, other)
	old := a.add(t, r, 1, accepted, r.Deadline)
	if _, err := s.consume(ctx, r, old); err != nil {
		t.Fatal(err)
	}
	newPolicy := r
	newPolicy.Limits = append([]Limit(nil), r.Limits...)
	newPolicy.Limits[0].Cap = 1
	cfg := configHash(newPolicy)
	data, err := json.Marshal(newPolicy.Limits)
	if err != nil {
		t.Fatal(err)
	}
	execLive(t, db, "UPDATE fc_guard SET frozen=1,gen=gen+1,policy_ver=policy_ver+1,limits_json=?,config_hash=? WHERE tenant=?", data, cfg[:], r.Tenant[:])
	event := a.add(t, other, 2, accepted, r.Deadline)
	out, err := s.consume(ctx, other, event)
	if err != nil || !out.Frozen || out.Correction || out.MaxOverage != 1 {
		t.Fatal("historical acceptance", out, err)
	}
	assertWindows(t, db, r, 6, 1)
	if _, err = reserve(ctx, db, opportunity(r, 18), r.Earliest); !errors.Is(err, ErrPlan) {
		t.Fatal(err)
	}
	t.Setenv("FREQUENCY_DSN", os.Getenv("FREQUENCY_READ_DSN"))
	reader := liveDB(t)
	if recovered, e := readOutcome(ctx, reader, a[event]); e != nil || recovered != out {
		t.Fatal("recovery", e)
	}
	forged := a[event]
	forged.Imp[0]++
	if _, e := readOutcome(ctx, reader, forged); e == nil {
		t.Fatal("misbound read")
	}
}

func TestSettlementRollback(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	r := seed(t, db, 22)
	book(t, db, r)
	a := trustedFixture{}
	s := settler{db, a}
	if _, err := s.consume(ctx, r, ID{}); err == nil {
		t.Fatal("empty")
	}
	event := a.add(t, r, 7, accepted, r.Deadline)
	orig := a[event]
	bad := orig
	bad.Generation++
	a[event] = bad
	if _, err := s.consume(ctx, r, event); err == nil {
		t.Fatal("wrong generation")
	}
	a[event] = orig
	execLive(t, db, "CREATE TRIGGER fail_fact AFTER INSERT ON fc_fact FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='rollback settlement'")
	_, err := s.consume(ctx, r, event)
	execLive(t, db, "DROP TRIGGER fail_fact")
	if err == nil {
		t.Fatal("failure swallowed")
	}
	if _, e := readOutcome(ctx, db, orig); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("orphan", e)
	}
	if status, e := inspect(ctx, db, r); e != nil || status != "held" {
		t.Fatal("lost hold", e)
	}
	assertWindows(t, db, r, 0, 0)
	if _, err = s.consume(ctx, r, event); err != nil {
		t.Fatal(err)
	}
	assertWindows(t, db, r, 3, 0)
}

func TestSettlementRace(t *testing.T) {
	ctx := t.Context()
	db := liveDB(t)
	r := seed(t, db, 23)
	book(t, db, r)
	a := trustedFixture{}
	event := a.add(t, r, 4, accepted, r.Deadline)
	start := make(chan struct{})
	done := make(chan error, 2)
	for _, pool := range []*sql.DB{db, liveDB(t)} {
		go func() {
			<-start
			_, err := (settler{pool, a}).consume(ctx, r, event)
			done <- err
		}()
	}
	close(start)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	assertWindows(t, db, r, 3, 0)
	changed := a[event]
	changed.Source[0]++
	a[event] = changed
	if _, err := (settler{db, a}).consume(ctx, r, event); err == nil {
		t.Fatal("conflict")
	}
}

func TestMissingSettlementInputs(t *testing.T) {
	ctx := t.Context()
	db := liveDB(t)
	r := seed(t, db, 24)
	a := trustedFixture{}
	s := settler{db, a}
	event := a.add(t, r, 2, accepted, r.Deadline)
	if _, err := s.consume(ctx, r, event); err == nil {
		t.Fatal("no hold")
	}
	book(t, db, r)
	execLive(t, db, "UPDATE fc_guard SET gen=gen-1 WHERE tenant=?", r.Tenant[:])
	if _, err := s.consume(ctx, r, event); err == nil {
		t.Fatal("future fence")
	}
	execLive(t, db, "UPDATE fc_guard SET gen=gen+1 WHERE tenant=?", r.Tenant[:])
	execLive(t, db, "UPDATE fc_allocation SET cap_count=cap_count+1 WHERE tenant=?", r.Tenant[:])
	if _, err := s.consume(ctx, r, event); err == nil {
		t.Fatal("allocation mismatch")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.consume(cancelled, r, event); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
